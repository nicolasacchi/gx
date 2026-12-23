package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

const artifactsURL = "/repos/o/r/issues/123/artifacts"

// artifactAPI fakes the issue artifact endpoints of o/r: 123 is an issue, 124
// a pull request, 125 an issue that was transferred.
type artifactAPI struct {
	requests  []string         // "METHOD /path?query"
	writes    []map[string]any // JSON bodies of the writes, in order
	listed    int              // artifacts on issue 123
	failPOST  int              // 1-based POST to refuse, 0 = none
	failWith  int              // status of that refusal
	typeOf2   string           // type of artifact 2
	patchWith int              // status of a refused PATCH, 0 = accept
	delStatus int
	delFirst  int // status of the first DELETE when it differs, 0 = same
	posts     int
}

func newArtifactAPI(t *testing.T) *artifactAPI {
	t.Helper()
	a := &artifactAPI{failWith: 422, typeOf2: "generic", delStatus: 204}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.requests = append(a.requests, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		reply := func(status int, v any) { w.WriteHeader(status); json.NewEncoder(w).Encode(v) }
		var sent map[string]any
		if r.Method != http.MethodGet {
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &sent)
			a.writes = append(a.writes, sent)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/o/r/issues/123":
			reply(200, map[string]any{"number": 123})
		case "GET /repos/o/r/issues/124":
			reply(200, map[string]any{"number": 124, "pull_request": map[string]any{"url": "x"}})
		case "GET /repos/o/r/issues/125":
			reply(200, map[string]any{"number": 7, "html_url": "https://github.com/o/r2/issues/7"})
		case "GET /repos/o/r/issues/124/artifacts":
			reply(200, []any{})
		case "GET " + artifactsURL:
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			items := []any{}
			for i := (page-1)*per + 1; i <= min(page*per, a.listed); i++ {
				items = append(items, fakeArtifact(i, "generic", fmt.Sprintf("doc %d", i), "corpo è"))
			}
			reply(200, items)
		case "GET " + artifactsURL + "/2":
			reply(200, map[string]any{
				"artifact":      fakeArtifact(2, a.typeOf2, "plan.md", "# Plan\n\n<b>è</b>\n"),
				"has_next_page": true, "total_count": 9,
				"versions": []any{map[string]any{"version": 9, "name": "plan.md", "body": "SECRET-OLD", "body_html": "h", "actor": nil, "created_at": nil}},
			})
		case "POST " + artifactsURL:
			a.posts++
			if a.posts == a.failPOST {
				reply(a.failWith, map[string]any{"message": fmt.Sprintf("refused %v", sent["body"])})
				return
			}
			reply(201, fakeArtifact(10+a.posts, sent["type"].(string), sent["name"].(string), sent["body"].(string)))
		case "PATCH " + artifactsURL + "/2":
			if a.patchWith != 0 {
				reply(a.patchWith, map[string]any{"message": fmt.Sprintf("refused %v", sent["body"])})
				return
			}
			out := fakeArtifact(2, a.typeOf2, "plan.md", "old")
			for k, v := range sent {
				out[k] = v
			}
			reply(200, out)
		case "DELETE " + artifactsURL + "/2":
			if a.delFirst != 0 {
				w.WriteHeader(a.delFirst)
				a.delFirst = 0
				return
			}
			if a.delStatus == 200 {
				reply(200, map[string]any{"number": 2})
				return
			}
			w.WriteHeader(a.delStatus)
		default:
			reply(404, map[string]any{"message": "Not Found"})
		}
	}))
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	t.Cleanup(func() { restore(); srv.Close() })
	return a
}

func fakeArtifact(n int, typ, name, body string) map[string]any {
	description := "short"
	if n == 1 { // only one: runGx reads stdout after the run, so output must fit the pipe
		description = strings.Repeat("è", 300)
	}
	return map[string]any{
		"id": 1000 + n, "number": n, "type": typ, "name": name, "body": body, "body_html": "<p>rendered</p>",
		"description": description, "html_url": fmt.Sprintf("https://github.com/o/r/issues/123/artifacts/%d", n),
		"creator": map[string]any{"login": "alice"}, "updated_by_actor": nil,
		"created_at": "2026-12-20T10:00:00Z", "updated_at": nil,
	}
}

func runArtifacts(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	stderr = captureStderr(func() { stdout, err = runGx(t, repoArgs(append([]string{"artifacts"}, args...)...)...) })
	return stdout, stderr, err
}

func TestArtifactsListPaging(t *testing.T) {
	cases := []struct {
		name       string
		listed     int
		args       []string
		wantRows   int
		wantPages  []string
		wantStderr string
	}{
		{"one short page", 3, nil, 3, []string{"?page=1&per_page=51"}, "artifacts: 3\n"},
		{"limit reached", 80, nil, 50, []string{"?page=1&per_page=51"}, "stopped at --limit 50, there are more"},
		{"exactly the limit", 50, nil, 50, []string{"?page=1&per_page=51"}, "artifacts: 50\n"},
		{"exactly the limit and a full page", 100, []string{"--limit", "100"}, 100,
			[]string{"?page=1&per_page=100", "?page=2&per_page=100"}, "artifacts: 100\n"},
		{"limit over one page keeps the page size", 260, []string{"--limit", "150"}, 150,
			[]string{"?page=1&per_page=100", "?page=2&per_page=100"}, "stopped at --limit 150"},
		{"0 reads all", 200, []string{"--limit", "0"}, 200,
			[]string{"?page=1&per_page=100", "?page=2&per_page=100", "?page=3&per_page=100"}, "artifacts: 200\n"},
		{"type filter", 1, []string{"--type", "embedded_html"}, 1, []string{"?page=1&per_page=51&type=embedded_html"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newArtifactAPI(t)
			api.listed = c.listed
			out, stderr, err := runArtifacts(t, append([]string{"list", "123"}, c.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			var rows []map[string]any
			if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != c.wantRows {
				t.Fatalf("got %d rows (%v), want %d", len(rows), err, c.wantRows)
			}
			var want []string
			for _, p := range c.wantPages {
				want = append(want, "GET "+artifactsURL+p)
			}
			if !slices.Equal(api.requests, want) {
				t.Errorf("requests = %v, want %v", api.requests, want)
			}
			if !strings.Contains(stderr, c.wantStderr) {
				t.Errorf("stderr %q lacks %q", stderr, c.wantStderr)
			}
		})
	}
}

func TestArtifactsListLeavesBodiesOut(t *testing.T) {
	api := newArtifactAPI(t)
	api.listed = 1
	for _, withBody := range []bool{false, true} {
		args := []string{"list", "123"}
		if withBody {
			args = append(args, "--with-body")
		}
		out, _, err := runArtifacts(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatal(err)
		}
		if _, ok := rows[0]["body"]; ok != withBody {
			t.Errorf("with-body=%v: body present = %v", withBody, ok)
		}
		if _, ok := rows[0]["body_html"]; ok {
			t.Error("body_html must never be printed")
		}
		if rows[0]["size"] != float64(len("corpo è")) || rows[0]["creator"] != "alice" || rows[0]["updated_by"] != "" {
			t.Errorf("row = %v", rows[0])
		}
		if d := []rune(rows[0]["description"].(string)); len(d) != 200 {
			t.Errorf("description has %d characters, want 200", len(d))
		}
	}
}

func TestArtifactsGet(t *testing.T) {
	newArtifactAPI(t)
	out, stderr, err := runArtifacts(t, "get", "123", "2")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["body"] != "# Plan\n\n<b>è</b>\n" || got["versions_total"] != float64(9) {
		t.Errorf("got %v", got)
	}
	if strings.Contains(out, "SECRET-OLD") || strings.Contains(out, "body_html") {
		t.Errorf("old bodies or body_html printed: %s", out)
	}
	if !strings.Contains(stderr, "newest 1 of 9") {
		t.Errorf("truncated history not reported: %q", stderr)
	}

	out, _, err = runArtifacts(t, "get", "123", "2", "--body-only")
	if err != nil || out != "# Plan\n\n<b>è</b>\n" {
		t.Errorf("--body-only must be the exact body, got %q, %v", out, err)
	}
	if _, _, err := runArtifacts(t, "get", "123", "2", "--body-only", "--json"); exitCodeOf(err) != 3 {
		t.Errorf("--body-only --json: exit %d, want 3", exitCodeOf(err))
	}
	if _, _, err := runArtifacts(t, "get", "123", "77"); exitCodeOf(err) != 4 {
		t.Errorf("missing artifact: exit %d, want 4", exitCodeOf(err))
	}
}

func TestArtifactsCreateTypesAndNames(t *testing.T) {
	dir := t.TempDir()
	md := writeFile(t, dir, "_plan (1).md", "# Plan")
	html := writeFile(t, dir, "Report.HTM", "<h1>R</h1>")
	csv := writeFile(t, dir, "my data.csv", "a,b")
	cases := []struct {
		name  string
		args  []string
		stdin string
		want  []string // "type|name|body"
	}{
		{"by extension and URL", []string{md, html, csv, " https://example.com/x?a=1#b "}, "", []string{
			"generic|plan 1.md|# Plan", "embedded_html|Report.HTM|<h1>R</h1>", "generic|my data.csv|a,b",
			"link|example.com|https://example.com/x?a=1#b"}},
		{"type and name override", []string{html, "--type", "plan", "--name", "My plan"}, "", []string{"plan|My plan|<h1>R</h1>"}},
		{"named link", []string{"https://example.com", "--name", "Dash"}, "", []string{"link|Dash|https://example.com"}},
		{"body", []string{"--body", "text", "--name", "Note"}, "", []string{"generic|Note|text"}},
		{"body file", []string{"--body-file", html}, "", []string{"embedded_html|Report.HTM|<h1>R</h1>"}},
		{"stdin", []string{"--body-file", "-", "--name", "In", "--type", "embedded_html"}, "piped\n", []string{"embedded_html|In|piped\n"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newArtifactAPI(t)
			setStdin(t, c.stdin)
			out, _, err := runArtifacts(t, append([]string{"create", "123"}, c.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			var sent []string
			for _, w := range api.writes {
				sent = append(sent, fmt.Sprintf("%s|%s|%s", w["type"], w["name"], w["body"]))
			}
			if !slices.Equal(sent, c.want) {
				t.Errorf("sent %q, want %q", sent, c.want)
			}
			var rows []map[string]any
			if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != len(c.want) {
				t.Fatalf("output %s: %v", out, err)
			}
			if rows[0]["number"] != float64(11) || rows[0]["body"] != nil || rows[0]["source"] == "" {
				t.Errorf("row = %v", rows[0])
			}
		})
	}
}

// setStdin makes os.Stdin read content for the test.
func setStdin(t *testing.T, content string) {
	t.Helper()
	f, err := os.Open(writeFile(t, t.TempDir(), "stdin", content))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

func TestArtifactsRefusedBeforeAnyRequest(t *testing.T) {
	dir := t.TempDir()
	ok := writeFile(t, dir, "ok.md", "text")
	empty := writeFile(t, dir, "empty.md", " \n")
	latin1 := writeFile(t, dir, "latin1.md", "perch\xe9")
	nul := writeFile(t, dir, "nul.txt", "a\x00b")
	pdf := writeFile(t, dir, "doc.pdf", "%PDF-1.7 ascii")
	symbols := writeFile(t, dir, "(((", "text")
	cases := []struct {
		args    []string
		wantErr string
	}{
		{[]string{"create", "123"}, "provide a file"},
		{[]string{"create", "x", ok}, "invalid issue number"},
		{[]string{"create", "123", ok, empty}, "is empty"},
		{[]string{"create", "123", ok, latin1}, "not UTF-8"},
		{[]string{"create", "123", nul}, "binary"},
		{[]string{"create", "123", pdf}, "binary"},
		{[]string{"create", "123", dir}, "cannot read"},
		{[]string{"create", "123", filepath.Join(dir, "nope.md")}, "cannot read"},
		{[]string{"create", "123", symbols}, "pass --name"},
		{[]string{"create", "123", "-"}, "--body-file -"},
		{[]string{"create", "123", "https://"}, "invalid URL"},
		{[]string{"create", "123", "https://example.com/a b"}, "invalid URL"},
		{[]string{"create", "123", "https://example.com", "--type", "plan"}, "always a link"},
		{[]string{"create", "123", ok, "--type", "link"}, "URL argument"},
		{[]string{"create", "123", ok, "--type", "nope"}, "invalid --type"},
		{[]string{"create", "123", ok, ok, "--name", "n"}, "one artifact"},
		{[]string{"create", "123", ok, "--name", " "}, "cannot be blank"},
		{[]string{"create", "123", ok, "--body", "x"}, "not both"},
		{[]string{"create", "123", "--body", "x"}, "--name is required"},
		{[]string{"create", "123", "--body", "", "--name", "n"}, "is empty"},
		{[]string{"create", "123", "--body", "x", "--body-file", ok, "--name", "n"}, "not both"},
		{[]string{"edit", "123", "2"}, "provide --name"},
		{[]string{"edit", "123", "0", "--name", "n"}, "invalid artifact number"},
		{[]string{"edit", "123", "2", "--name", ""}, "cannot be blank"},
		{[]string{"edit", "123", "2", "--body-file", latin1}, "not UTF-8"},
		{[]string{"edit", "123", "2", "--body-file", ""}, "needs a file name"},
		{[]string{"list", "123", "--type", "nope"}, "invalid --type"},
	}
	api := newArtifactAPI(t)
	for _, c := range cases {
		_, _, err := runArtifacts(t, c.args...)
		if exitCodeOf(err) != 3 || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%q: exit %d, err %v; want exit 3 with %q", c.args, exitCodeOf(err), err, c.wantErr)
		}
	}
	if len(api.requests) != 0 {
		t.Errorf("requests sent: %v", api.requests)
	}
}

func TestArtifactsCreatePartialFailure(t *testing.T) {
	dir := t.TempDir()
	one, two, three := writeFile(t, dir, "one.md", "1"), writeFile(t, dir, "two.md", "2"), writeFile(t, dir, "three.md", "3")
	for _, c := range []struct {
		status, wantExit int
		wantUnsure       bool
	}{{422, 3, false}, {403, 2, false}, {500, 1, true}} {
		t.Run(strconv.Itoa(c.status), func(t *testing.T) {
			api := newArtifactAPI(t)
			api.failPOST, api.failWith = 2, c.status
			_, stderr, err := runArtifacts(t, "create", "123", one, two, three)
			if exitCodeOf(err) != c.wantExit {
				t.Errorf("exit %d, want %d (%v)", exitCodeOf(err), c.wantExit, err)
			}
			for _, want := range []string{
				"1 artifact(s) were already created", one + " → artifact 11 https://github.com/o/r/issues/123/artifacts/11",
				"failed: " + two, "not attempted: " + three,
			} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr)
				}
			}
			if got := strings.Contains(stderr, "may have been created anyway"); got != c.wantUnsure {
				t.Errorf("unsure note = %v, want %v", got, c.wantUnsure)
			}
			if api.posts != 2 {
				t.Errorf("%d POSTs, want 2 (stop at the failure, no retry)", api.posts)
			}
		})
	}
}

func TestArtifactsEdit(t *testing.T) {
	file := writeFile(t, t.TempDir(), "new.md", "new text\n")
	cases := []struct {
		name string
		typ  string
		args []string
		want map[string]any // nil = refused, nothing sent
	}{
		{"name only", "generic", []string{"--name", "N2"}, map[string]any{"name": "N2"}},
		{"body file only", "plan", []string{"--body-file", file}, map[string]any{"body": "new text\n"}},
		{"both", "embedded_html", []string{"--name", "N2", "--body", "<p>"}, map[string]any{"name": "N2", "body": "<p>"}},
		{"link URL is trimmed", "link", []string{"--body", " https://example.com/n\n"}, map[string]any{"body": "https://example.com/n"}},
		{"link needs a URL", "link", []string{"--body", "text"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newArtifactAPI(t)
			api.typeOf2 = c.typ
			out, _, err := runArtifacts(t, append([]string{"edit", "123", "2"}, c.args...)...)
			if c.want == nil {
				if exitCodeOf(err) != 3 || len(api.writes) != 0 {
					t.Fatalf("exit %d, writes %v; want a refusal", exitCodeOf(err), api.writes)
				}
				return
			}
			if err != nil || len(api.writes) != 1 || fmt.Sprint(api.writes[0]) != fmt.Sprint(c.want) {
				t.Fatalf("sent %v (%v), want %v", api.writes, err, c.want)
			}
			if strings.Contains(out, `"body"`) {
				t.Errorf("body echoed: %s", out)
			}
		})
	}
}

func TestArtifactsDelete(t *testing.T) {
	api := newArtifactAPI(t)
	if _, _, err := runArtifacts(t, "delete", "123", "2"); exitCodeOf(err) != 6 || len(api.requests) != 0 {
		t.Fatalf("without --yes: exit %d, requests %v; want 6 and none", exitCodeOf(err), api.requests)
	}
	for _, status := range []int{204, 200} {
		api := newArtifactAPI(t)
		api.delStatus = status
		_, stderr, err := runArtifacts(t, "delete", "123", "2", "--yes")
		if err != nil || !strings.Contains(stderr, "artifact 2 (plan.md) deleted") {
			t.Errorf("%d: err %v, stderr %q", status, err, stderr)
		}
		if last := api.requests[len(api.requests)-1]; last != "DELETE "+artifactsURL+"/2" {
			t.Errorf("%d: last request %q", status, last)
		}
	}
}

func TestArtifactsDryRun(t *testing.T) {
	doc := writeFile(t, t.TempDir(), "doc.md", "WHOLE-BODY")
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"create", "123", doc, "https://example.com/x"}, []string{
			"would POST", artifactsURL, `target: o/r#123, type: generic, name: "doc.md", size: 10 bytes`,
			`type: link, name: "example.com", size: 21 bytes`}},
		{[]string{"edit", "123", "2", "--name", "N2", "--body-file", doc}, []string{
			"would PATCH", artifactsURL + "/2", `type: generic, name: "plan.md" → "N2", size: 18 bytes → 10 bytes`}},
		{[]string{"delete", "123", "2", "--yes"}, []string{
			"would DELETE", artifactsURL + "/2", `artifact 2, type: generic, name: "plan.md", size: 18 bytes`}},
	}
	for _, c := range cases {
		t.Run(c.args[0], func(t *testing.T) {
			api := newArtifactAPI(t)
			_, stderr, err := runArtifacts(t, append(c.args, "--dry-run")...)
			if exitCodeOf(err) != 0 || len(api.writes) != 0 {
				t.Fatalf("exit %d (%v), writes %v", exitCodeOf(err), err, api.writes)
			}
			for _, w := range c.want {
				if !strings.Contains(stderr, w) {
					t.Errorf("stderr lacks %q:\n%s", w, stderr)
				}
			}
			if strings.Contains(stderr, "WHOLE-BODY") {
				t.Errorf("body printed:\n%s", stderr)
			}
		})
	}
}

func TestArtifactsNeedAnIssue(t *testing.T) {
	for _, issue := range []struct{ number, want string }{
		{"124", "is a pull request"}, {"125", "moved to https://github.com/o/r2/issues/7"},
	} {
		for _, args := range [][]string{
			{"list"}, {"get", "2"}, {"create", "--body", "x", "--name", "n"}, {"edit", "2", "--name", "n"}, {"delete", "2", "--yes"},
		} {
			if args[0] == "list" && issue.number == "125" {
				continue // the list itself fails, 404
			}
			api := newArtifactAPI(t)
			full := append([]string{args[0], issue.number}, args[1:]...)
			_, _, err := runArtifacts(t, full...)
			if exitCodeOf(err) != 3 || !strings.Contains(err.Error(), issue.want) {
				t.Errorf("%v: exit %d, err %v; want exit 3 with %q", full, exitCodeOf(err), err, issue.want)
			}
			if len(api.writes) != 0 {
				t.Errorf("%v: sent %v", full, api.writes)
			}
		}
	}
}

func TestArtifactsSymlinks(t *testing.T) {
	dir := t.TempDir()
	key := writeFile(t, dir, "id_ed25519", "PRIVATE KEY")
	conf := writeFile(t, dir, "hosts.yml", "token: x")
	md := writeFile(t, dir, "real.markdown", "text")
	html := writeFile(t, dir, "real.html", "<p>")
	link := func(target, name string) string { return symlink(t, target, filepath.Join(dir, name)) }
	cases := []struct {
		name, path string
		refused    bool
	}{
		{"md to a key", link(key, "a.md"), true},
		{"md to html", link(html, "b.md"), true},
		{"html to a key", link(key, "c.html"), true},
		{"same extension, not a document", link(conf, "d.yml"), true},
		{"no extension", link(key, "notes"), true},
		{"chain ending in a key", link(link(key, "e1.md"), "e2.md"), true},
		{"md to markdown", link(md, "f.md"), false},
		{"htm to html", link(html, "g.htm"), false},
	}
	for _, c := range cases {
		for _, args := range [][]string{
			{"create", "123", c.path}, {"create", "123", "--body-file", c.path}, {"edit", "123", "2", "--body-file", c.path},
		} {
			t.Run(c.name+" "+strings.Join(args[:len(args)-1], " "), func(t *testing.T) {
				api := newArtifactAPI(t)
				_, _, err := runArtifacts(t, args...)
				if !c.refused {
					if err != nil || len(api.writes) != 1 {
						t.Errorf("err %v, %d writes; want it sent", err, len(api.writes))
					}
					return
				}
				if exitCodeOf(err) != 3 || !strings.Contains(err.Error(), "is a symlink to") || len(api.requests) != 0 {
					t.Errorf("exit %d, err %v, requests %v; want a refusal before any request", exitCodeOf(err), err, api.requests)
				}
			})
		}
	}
}

// On Linux /dev/stdin is a symlink to the redirected file. The test runs itself
// again, because only a new process gets a file as its standard input.
func TestReadDocumentDevStdin(t *testing.T) {
	const child = "GX_TEST_READ_DEV_STDIN"
	if os.Getenv(child) != "" {
		if got, err := readDocument("/dev/stdin"); err != nil || got != "redirected" {
			t.Fatalf("got %q, %v", got, err)
		}
		return
	}
	if _, err := os.Stat("/dev/stdin"); err != nil {
		t.Skip("no /dev/stdin here")
	}
	in, err := os.Open(writeFile(t, t.TempDir(), "notes.txt", "redirected"))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestReadDocumentDevStdin$")
	cmd.Env = append(os.Environ(), child+"=1")
	cmd.Stdin = in
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// A link's URL may carry credentials: they are sent, never shown.
func TestArtifactsNeverShowURLCredentials(t *testing.T) {
	const link = "https://user:SECRET@example.com/x?key=SECRET#SECRET"
	const shown = "https://***@example.com/x?key=***#***"
	doc := writeFile(t, t.TempDir(), "doc.md", "text")
	cases := []struct {
		name  string
		args  []string
		setup func(*artifactAPI)
		exit  int
		want  string // in stdout, stderr or the error
	}{
		{"dry-run", []string{"create", "123", link, "--dry-run"}, nil, 0, "from: " + shown},
		{"created", []string{"create", "123", link}, nil, 0, shown},
		{"refused, quoted by GitHub", []string{"create", "123", link}, func(a *artifactAPI) { a.failPOST = 1 }, 3, "failed: " + shown},
		{"unclear", []string{"create", "123", link}, func(a *artifactAPI) { a.failPOST, a.failWith = 1, 502 }, 1, shown + " may have been created"},
		{"created before a failure, and not attempted", []string{"create", "123", link, doc, link}, func(a *artifactAPI) { a.failPOST = 2 }, 3, shown + " → artifact 11"},
		{"--type with a URL", []string{"create", "123", link, "--type", "plan"}, nil, 3, shown},
		{"invalid URL", []string{"create", "123", "https://user:SECRET@example.com/a b"}, nil, 3, "***@example.com"},
		{"unparseable URL", []string{"create", "123", "https://user:SE/SECRET@example.com"}, nil, 3, "***@example.com"},
		{"other scheme", []string{"create", "123", "ftp://user:SECRET@example.com/x"}, nil, 3, "cannot read ftp://***@example.com/x"},
		{"no slashes", []string{"create", "123", "https:user:SECRET@example.com/x"}, nil, 3, "cannot read https:***@example.com/x"},
		{"no scheme", []string{"create", "123", "user:SECRET@example.com/x"}, nil, 3, "cannot read ***@example.com/x"},
		{"mistyped scheme, query only", []string{"create", "123", "htps//example.com/x?sig=SECRET"}, nil, 3, "cannot read htps//example.com/x?***"},
		{"issue number forgotten, no scheme", []string{"create", "example.com/x?sig=SECRET"}, nil, 3, "invalid issue number"},
		{"issue number forgotten", []string{"create", link}, nil, 3, "invalid issue number"},
		{"edit dry-run", []string{"edit", "123", "2", "--body", link, "--dry-run"}, nil, 0, "type: link"},
		{"edit refused, quoted by GitHub", []string{"edit", "123", "2", "--body", link}, func(a *artifactAPI) { a.patchWith = 422 }, 3, shown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newArtifactAPI(t)
			api.typeOf2 = "link"
			if c.setup != nil {
				c.setup(api)
			}
			out, stderr, err := runArtifacts(t, c.args...)
			all := fmt.Sprintf("%s\n%s\n%v", out, stderr, err)
			if exitCodeOf(err) != c.exit || !strings.Contains(all, c.want) {
				t.Errorf("exit %d, want %d with %q:\n%s", exitCodeOf(err), c.exit, c.want, all)
			}
			if strings.Contains(all, "SECRET") || strings.Contains(all, "user:") {
				t.Errorf("credentials shown:\n%s", all)
			}
			for _, w := range api.writes {
				if w["type"] == "link" && w["body"] != link {
					t.Errorf("sent %v, want the URL unchanged", w["body"])
				}
			}
		})
	}
}

func TestArtifactsEditUnclear(t *testing.T) {
	for status, wantNote := range map[int]bool{500: true, 422: false, 403: false} {
		api := newArtifactAPI(t)
		api.patchWith = status
		_, stderr, err := runArtifacts(t, "edit", "123", "2", "--name", "N2")
		if err == nil || strings.Contains(stderr, "may have been applied anyway") != wantNote {
			t.Errorf("%d: err %v, note wanted %v, stderr %q", status, err, wantNote, stderr)
		}
		if len(api.writes) != 1 {
			t.Errorf("%d: %d PATCHes, want 1", status, len(api.writes))
		}
	}
	newArtifactAPI(t)
	if _, stderr, _ := runArtifacts(t, "edit", "123", "2", "--name", "N2", "--dry-run"); strings.Contains(stderr, "may have been") {
		t.Errorf("dry-run warns: %q", stderr)
	}
}

func TestArtifactsDeleteNotFound(t *testing.T) {
	for _, c := range []struct {
		name        string
		first       int
		wantUnclear bool
	}{{"after a retry", 502, true}, {"on the only attempt", 0, false}} {
		t.Run(c.name, func(t *testing.T) {
			api := newArtifactAPI(t)
			api.delFirst, api.delStatus = c.first, 404
			_, _, err := runArtifacts(t, "delete", "123", "2", "--yes")
			if exitCodeOf(err) != 4 {
				t.Fatalf("exit %d (%v), want 4", exitCodeOf(err), err)
			}
			// The error itself, because that is what the program prints.
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || strings.Contains(apiErr.Error(), "may have deleted it") != c.wantUnclear {
				t.Errorf("err %v, want the explanation: %v", err, c.wantUnclear)
			}
		})
	}
}

func TestArtifactsDeleteUnclear(t *testing.T) {
	api := newArtifactAPI(t)
	api.delStatus = 502
	_, stderr, err := runArtifacts(t, "delete", "123", "2", "--yes")
	if exitCodeOf(err) != 1 || !strings.Contains(stderr, "may have been deleted anyway") {
		t.Errorf("exit %d (%v), stderr %q", exitCodeOf(err), err, stderr)
	}
}
