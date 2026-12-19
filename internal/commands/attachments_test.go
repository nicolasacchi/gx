package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nicolasacchi/gx/internal/attach"
	"github.com/nicolasacchi/gx/internal/client"
)

// attachAPI fakes api.github.com and uploads.github.com for the attachment
// flows and records every request.
type attachAPI struct {
	mu         sync.Mutex
	requests   []string            // "METHOD /path"
	uploads    []string            // upload names, in order
	writes     map[string][]string // "METHOD /path" → JSON bodies sent
	repoStatus int
	upStatus   int
	postStatus int // status for POST /repos/o/r/issues
}

func (a *attachAPI) count(prefix string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.requests {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

// sentBody returns the "body" field of the only write to key.
func (a *attachAPI) sentBody(t *testing.T, key string) string {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.writes[key]) != 1 {
		t.Fatalf("want exactly one %s, got %d (requests: %v)", key, len(a.writes[key]), a.requests)
	}
	var b struct {
		Body string `json:"body"`
	}
	_ = json.Unmarshal([]byte(a.writes[key][0]), &b)
	return b.Body
}

func newAttachAPI(t *testing.T) *attachAPI {
	t.Helper()
	a := &attachAPI{writes: map[string][]string{}, repoStatus: 200, upStatus: 201, postStatus: 201}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		key := r.Method + " " + r.URL.Path
		a.requests = append(a.requests, key)
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		reply := func(status int, s string) { w.WriteHeader(status); io.WriteString(w, s) }
		switch {
		case r.URL.Path == "/user-attachments/assets":
			if a.upStatus != 201 {
				reply(a.upStatus, `{"message":"upload refused"}`)
				return
			}
			name := r.URL.Query().Get("name")
			a.uploads = append(a.uploads, name)
			reply(201, fmt.Sprintf(`{"url":"https://github.com/user-attachments/assets/%d-%s"}`, len(a.uploads), name))
		case r.URL.Path == "/repos/o/r":
			if a.repoStatus != 200 {
				reply(a.repoStatus, `{"message":"Not Found"}`)
				return
			}
			reply(200, `{"id":4242,"full_name":"o/r","private":true}`)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/123":
			reply(200, `{"number":123,"title":"T","state":"open","body":"Existing body"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/comments/555":
			reply(200, `{"id":555,"body":"Old comment"}`)
		case r.Method != http.MethodGet:
			a.writes[key] = append(a.writes[key], string(body))
			if key == "POST /repos/o/r/issues" && a.postStatus != 201 {
				reply(a.postStatus, `{"message":"Validation Failed"}`)
				return
			}
			reply(200, `{"number":123,"id":555,"html_url":"https://x/123","title":"T"}`)
		default:
			reply(200, `{}`)
		}
	}))
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	restoreUploads := client.OverrideUploadsEndpoint(srv.URL)
	t.Cleanup(func() { restore(); restoreUploads(); srv.Close() })
	return a
}

// exitCodeOf mirrors Execute's mapping of a command error to an exit code.
func exitCodeOf(err error) int {
	if err == nil || errors.Is(err, client.ErrDryRun) {
		return 0
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ExitCode()
	}
	return 1
}

func repoArgs(args ...string) []string {
	return append(args, "--token", "tok", "--owner", "o", "--repo", "r")
}

// writeFile creates dir/name with content and returns its path.
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// symlink creates link pointing at target and returns link.
func symlink(t *testing.T, target, link string) string {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func TestAttachmentsUpload(t *testing.T) {
	dir := t.TempDir()
	png := writeFile(t, dir, "orders-by-week.png", "\x89PNG fake")
	mp4 := writeFile(t, dir, "clip.mp4", "ftypmp42 fake")
	csv := writeFile(t, dir, "data.csv", "a,b\n1,2\n")
	webp := writeFile(t, dir, "chart.webp", "RIFF fake")
	huge := filepath.Join(dir, "huge.png")
	f, _ := os.Create(huge)
	f.Truncate(attach.MaxImageBytes + 1)
	f.Close()

	cases := []struct {
		name        string
		args        []string
		setup       func(*attachAPI)
		wantExit    int
		wantUploads int
		wantRepoGet int
		wantOut     []string
		wantStderr  []string
		wantErr     string
	}{
		{name: "success: image and video", args: []string{png, mp4}, wantUploads: 2, wantRepoGet: 1,
			wantOut: []string{
				`"file": "` + png + `"`,
				`"url": "https://github.com/user-attachments/assets/1-orders-by-week.png"`,
				`"markdown": "![orders-by-week](https://github.com/user-attachments/assets/1-orders-by-week.png)"`,
				`"markdown": "https://github.com/user-attachments/assets/2-clip.mp4"`,
			}},
		{name: "same file twice uploads once", args: []string{png, png}, wantUploads: 1, wantRepoGet: 1},
		{name: "401 is an auth error", args: []string{png}, setup: func(a *attachAPI) { a.upStatus = 401 }, wantExit: 2, wantRepoGet: 1},
		{name: "404 repo is not found, nothing uploaded", args: []string{png}, setup: func(a *attachAPI) { a.repoStatus = 404 }, wantExit: 4, wantRepoGet: 1},
		{name: "422 from GitHub is a validation error", args: []string{png}, setup: func(a *attachAPI) { a.upStatus = 422 }, wantExit: 3, wantRepoGet: 1},
		{name: "oversize refused before any request", args: []string{huge}, wantExit: 3,
			wantStderr: nil},
		{name: "unknown type refused before any request", args: []string{png, webp}, wantExit: 3},
		{name: "csv refused before any request, pointing to the web UI", args: []string{png, csv}, wantExit: 3,
			wantErr: "attach a .csv file in the GitHub web UI"},
		{name: "missing file refused before any request", args: []string{filepath.Join(dir, "nope.png")}, wantExit: 3},
		{name: "dry-run lists the uploads and sends nothing", args: []string{png, mp4, "--dry-run"}, wantRepoGet: 1,
			wantStderr: []string{"--dry-run: would upload 2 file(s) to o/r (repository id 4242)", png + "  9 bytes  image/png", mp4 + "  13 bytes  video/mp4"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newAttachAPI(t)
			if tc.setup != nil {
				tc.setup(api)
			}
			var out string
			var err error
			stderr := captureStderr(func() {
				out, err = runGx(t, repoArgs(append([]string{"attachments", "upload", "--json"}, tc.args...)...)...)
			})
			if got := exitCodeOf(err); got != tc.wantExit {
				t.Fatalf("exit %d want %d (err=%v stderr=%q)", got, tc.wantExit, err, stderr)
			}
			if got := len(api.uploads); got != tc.wantUploads {
				t.Fatalf("uploads %d want %d", got, tc.wantUploads)
			}
			if got := api.count("GET /repos/o/r"); got != tc.wantRepoGet {
				t.Fatalf("repo lookups %d want %d (requests %v)", got, tc.wantRepoGet, api.requests)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error %v lacks %q", err, tc.wantErr)
			}
			if tc.wantExit == 3 && tc.setup == nil && len(api.requests) != 0 {
				t.Fatalf("client-side validation must fail before any request, got %v", api.requests)
			}
			for _, w := range tc.wantOut {
				if !strings.Contains(out, w) {
					t.Errorf("stdout lacks %s:\n%s", w, out)
				}
			}
			for _, w := range tc.wantStderr {
				if !strings.Contains(stderr, w) {
					t.Errorf("stderr lacks %q:\n%s", w, stderr)
				}
			}
		})
	}
}

func TestAttachAndUploadLocalImagesOnWrites(t *testing.T) {
	dir := t.TempDir()
	chart := writeFile(t, dir, "chart.png", "\x89PNG fake")
	mp4 := writeFile(t, dir, "clip.mp4", "ftyp fake")
	bodyFile := writeFile(t, dir, "body.md", "Weekly orders:\n\n![orders](chart.png)\n\nAgain: ![again](./chart.png \"t\")\n\n"+
		"Remote: ![logo](https://example.com/logo.png) and ![old](http://example.com/a.png)\n")
	u1 := "https://github.com/user-attachments/assets/1-chart.png"
	u2 := "https://github.com/user-attachments/assets/2-clip.mp4"

	cases := []struct {
		name        string
		args        []string
		chdir       string
		setup       func(*attachAPI)
		writeKey    string // the write whose body is checked
		wantBody    string
		wantUploads []string
		wantExit    int
		wantStderr  string
		noWrites    bool
		noRequests  bool // nothing at all reaches GitHub, not even a read
	}{
		{name: "issues create --attach appends to --body",
			args:     []string{"issues", "create", "--title", "T", "--body", "Weekly orders", "--attach", chart, "--attach", mp4},
			writeKey: "POST /repos/o/r/issues", wantBody: "Weekly orders\n\n![chart](" + u1 + ")\n\n" + u2,
			wantUploads: []string{"chart.png", "clip.mp4"}},
		{name: "issues edit --attach without a body appends to the current body",
			args:     []string{"issues", "edit", "123", "--attach", chart},
			writeKey: "PATCH /repos/o/r/issues/123", wantBody: "Existing body\n\n![chart](" + u1 + ")",
			wantUploads: []string{"chart.png"}},
		{name: "comments add --attach alone",
			args:     []string{"comments", "add", "123", "--attach", chart},
			writeKey: "POST /repos/o/r/issues/123/comments", wantBody: "![chart](" + u1 + ")",
			wantUploads: []string{"chart.png"}},
		{name: "comments edit --attach without a body appends to the current comment",
			args:     []string{"comments", "edit", "555", "--attach", mp4},
			writeKey: "PATCH /repos/o/r/issues/comments/555", wantBody: "Old comment\n\nhttps://github.com/user-attachments/assets/1-clip.mp4",
			wantUploads: []string{"clip.mp4"}},
		{name: "--upload-local-images: two references to one file, one upload; URLs untouched",
			args:     []string{"comments", "add", "123", "--file", bodyFile, "--upload-local-images"},
			writeKey: "POST /repos/o/r/issues/123/comments",
			wantBody: "Weekly orders:\n\n![orders](" + u1 + ")\n\nAgain: ![again](" + u1 + " \"t\")\n\n" +
				"Remote: ![logo](https://example.com/logo.png) and ![old](http://example.com/a.png)\n",
			wantUploads: []string{"chart.png"}},
		{name: "--upload-local-images + --attach of the same file: rewritten, not appended",
			args:     []string{"issues", "create", "--title", "T", "--body-file", bodyFile, "--upload-local-images", "--attach", chart, "--attach", mp4},
			writeKey: "POST /repos/o/r/issues",
			wantBody: "Weekly orders:\n\n![orders](" + u1 + ")\n\nAgain: ![again](" + u1 + " \"t\")\n\n" +
				"Remote: ![logo](https://example.com/logo.png) and ![old](http://example.com/a.png)\n\n" + u2,
			wantUploads: []string{"chart.png", "clip.mp4"}},
		{name: "--upload-local-images with --body resolves against the working directory",
			args: []string{"issues", "edit", "123", "--body", "See ![c](chart.png) and ![m](missing.png)", "--upload-local-images"}, chdir: dir,
			writeKey: "PATCH /repos/o/r/issues/123", wantBody: "See ![c](" + u1 + ") and ![m](missing.png)",
			wantUploads: []string{"chart.png"}, wantStderr: "missing.png: no such file, left unchanged"},
		{name: "--upload-local-images without a body is a validation error",
			args: []string{"issues", "edit", "123", "--upload-local-images", "--title", "x"}, wantExit: 3, noWrites: true},
		{name: "--upload-local-images refuses a non-image file the body points at, before any request",
			args:     []string{"comments", "add", "123", "--body", "![x](" + writeFile(t, dir, "settings.json", `{"token":"s3cret"}`) + ")", "--upload-local-images"},
			wantExit: 3, noWrites: true, noRequests: true},
		{name: "--upload-local-images refuses a .png symlink to a key file, before any request",
			args: []string{"comments", "add", "123", "--body", "![x](" + symlink(t, writeFile(t, dir, "id_ed25519", "PRIVATE KEY"), filepath.Join(dir, "planted.png")) + ")",
				"--upload-local-images"},
			wantExit: 3, noWrites: true, noRequests: true},
		{name: "--upload-local-images leaves code in quotes and HTML comments alone",
			args:  []string{"comments", "add", "123", "--body", "> ```\n> ![q](chart.png)\n> ```\n<!-- ![h](report.pdf) -->\n![v](chart.png)", "--upload-local-images"},
			chdir: dir, writeKey: "POST /repos/o/r/issues/123/comments",
			wantBody:    "> ```\n> ![q](chart.png)\n> ```\n<!-- ![h](report.pdf) -->\n![v](" + u1 + ")",
			wantUploads: []string{"chart.png"}},
		{name: "--attach of an unsupported type fails before any request",
			args: []string{"issues", "create", "--title", "T", "--attach", writeFile(t, dir, "x.exe", "MZ")}, wantExit: 3, noWrites: true},
		{name: "--attach of a csv after an image: nothing uploaded, no issue, no request",
			args:     []string{"issues", "create", "--title", "T", "--attach", chart, "--attach", writeFile(t, dir, "moves.csv", "a,b\n")},
			wantExit: 3, noWrites: true, noRequests: true},
		{name: "dry-run: no upload, no issue",
			args: []string{"issues", "create", "--title", "T", "--attach", chart, "--dry-run"}, noWrites: true,
			wantStderr: "--dry-run: would upload 1 file(s) to o/r (repository id 4242)"},
		{name: "dry-run before the subcommand: no upload, no comment",
			args: append([]string{"--dry-run"}, "comments", "add", "123", "--file", bodyFile, "--upload-local-images"), noWrites: true,
			wantStderr: "chart.png  9 bytes  image/png"},
		{name: "a failed write after the upload reports the orphan",
			args:  []string{"issues", "create", "--title", "T", "--attach", chart},
			setup: func(a *attachAPI) { a.postStatus = 422 }, wantExit: 3, wantUploads: []string{"chart.png"},
			wantStderr: "orphans unless a body references them"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newAttachAPI(t)
			if tc.setup != nil {
				tc.setup(api)
			}
			if tc.chdir != "" {
				t.Chdir(tc.chdir)
			}
			var err error
			stderr := captureStderr(func() { _, err = runGx(t, repoArgs(tc.args...)...) })
			if got := exitCodeOf(err); got != tc.wantExit {
				t.Fatalf("exit %d want %d (err=%v stderr=%q)", got, tc.wantExit, err, stderr)
			}
			if strings.Join(api.uploads, ",") != strings.Join(tc.wantUploads, ",") {
				t.Fatalf("uploads %v want %v", api.uploads, tc.wantUploads)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr lacks %q:\n%s", tc.wantStderr, stderr)
			}
			if tc.noRequests && len(api.requests) != 0 {
				t.Fatalf("expected no request at all, got %v", api.requests)
			}
			if tc.noWrites {
				if len(api.writes) != 0 || len(api.uploads) != 0 {
					t.Fatalf("expected no writes, got uploads=%v writes=%v", api.uploads, api.writes)
				}
				return
			}
			if tc.writeKey != "" && tc.wantExit == 0 {
				if got := api.sentBody(t, tc.writeKey); got != tc.wantBody {
					t.Fatalf("body sent:\n%q\nwant:\n%q", got, tc.wantBody)
				}
			}
		})
	}
}
