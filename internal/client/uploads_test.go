package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// uploadCall is what the fake uploads host saw.
type uploadCall struct {
	method, path, name, contentType, repositoryID string
	headers                                       http.Header
	body                                          []byte
}

// uploadServer fakes both api.github.com (GET /repos/o/r) and
// uploads.github.com. statuses lists the upload responses in order (the last
// one repeats); 201 answers {"url": ...}.
type uploadServer struct {
	mu        sync.Mutex
	uploads   []uploadCall
	repoGets  int
	repoCode  int
	statuses  []int
	headers   map[int]http.Header
	noURL     bool
	assetURL  string // overrides the URL a 201 answers with
	errorBody string
}

func newUploadServer(t *testing.T, statuses ...int) *uploadServer {
	t.Helper()
	us := &uploadServer{repoCode: 200, statuses: statuses, headers: map[int]http.Header{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		us.mu.Lock()
		defer us.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/repos/o/r" {
			us.repoGets++
			if us.repoCode != 200 {
				w.WriteHeader(us.repoCode)
				io.WriteString(w, `{"message":"Not Found"}`)
				return
			}
			io.WriteString(w, `{"id":987654,"full_name":"o/r","private":true}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		q := r.URL.Query()
		us.uploads = append(us.uploads, uploadCall{
			method: r.Method, path: r.URL.Path, name: q.Get("name"), contentType: q.Get("content_type"),
			repositoryID: q.Get("repository_id"), headers: r.Header.Clone(), body: body,
		})
		status := 201
		if n := len(us.statuses); n > 0 {
			i := len(us.uploads) - 1
			if i >= n {
				i = n - 1
			}
			status = us.statuses[i]
		}
		for k, v := range us.headers[status] {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		switch {
		case status == 201 && us.noURL:
			io.WriteString(w, `{}`)
		case status == 201 && us.assetURL != "":
			io.WriteString(w, `{"url":"`+us.assetURL+`"}`)
		case status == 201:
			io.WriteString(w, `{"url":"https://github.com/user-attachments/assets/0b7e1e2c-uuid"}`)
		case us.errorBody != "":
			io.WriteString(w, us.errorBody)
		default:
			io.WriteString(w, `{"message":"nope"}`)
		}
	}))
	restore := OverrideEndpoints(srv.URL, srv.URL)
	restoreUploads := OverrideUploadsEndpoint(srv.URL)
	t.Cleanup(func() { restore(); restoreUploads(); srv.Close() })
	return us
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	rp, wp, _ := os.Pipe()
	os.Stderr = wp
	fn()
	wp.Close()
	os.Stderr = old
	b, _ := io.ReadAll(rp)
	return string(b)
}

var pngBytes = []byte("\x89PNG\r\n\x1a\nfake")

func TestUploadAttachmentSendsTheVerifiedRequest(t *testing.T) {
	us := newUploadServer(t)
	c := New("secret-token", "o", "r", false)
	ctx := context.Background()
	id, err := c.RepositoryID(ctx)
	if err != nil || id != 987654 {
		t.Fatalf("RepositoryID = %d, %v", id, err)
	}
	u, err := c.UploadAttachment(ctx, id, "orders by week.png", "image/png", pngBytes)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if u != "https://github.com/user-attachments/assets/0b7e1e2c-uuid" {
		t.Fatalf("url = %q", u)
	}
	if len(us.uploads) != 1 {
		t.Fatalf("want 1 upload, got %d", len(us.uploads))
	}
	got := us.uploads[0]
	checks := map[string][2]string{
		"method":                         {got.method, "POST"},
		"path":                           {got.path, "/user-attachments/assets"},
		"name":                           {got.name, "orders by week.png"},
		"content_type":                   {got.contentType, "image/png"},
		"repository_id":                  {got.repositoryID, "987654"},
		"Authorization":                  {got.headers.Get("Authorization"), "Bearer secret-token"},
		"Accept":                         {got.headers.Get("Accept"), "application/json"},
		"Content-Type":                   {got.headers.Get("Content-Type"), "image/png"},
		"X-GitHub-Api-Version (omitted)": {got.headers.Get("X-GitHub-Api-Version"), ""},
	}
	for k, v := range checks {
		if v[0] != v[1] {
			t.Errorf("%s = %q want %q", k, v[0], v[1])
		}
	}
	if !bytes.Equal(got.body, pngBytes) {
		t.Errorf("body = %q want the raw file bytes", got.body)
	}
	// The repository id is cached: a second lookup sends nothing.
	if _, err := c.RepositoryID(ctx); err != nil || us.repoGets != 1 {
		t.Errorf("RepositoryID not cached: gets=%d err=%v", us.repoGets, err)
	}
}

func TestUploadAttachmentErrors(t *testing.T) {
	cases := []struct {
		name        string
		statuses    []int
		headers     map[int]http.Header
		errorBody   string
		noURL       bool
		assetURL    string
		wantExit    int
		wantMsg     string
		wantUploads int
		wantURL     bool
	}{
		{name: "401 bad credentials", statuses: []int{401}, wantExit: 2, wantMsg: "bad credentials", wantUploads: 1},
		{name: "403 refused", statuses: []int{403}, wantExit: 2, wantMsg: "cannot attach files", wantUploads: 1},
		{name: "404 means no write access", statuses: []int{404}, wantExit: 2, wantMsg: "needs write (push) access to o/r", wantUploads: 1},
		{name: "422 rejected (oversize)", statuses: []int{422}, errorBody: `{"message":"Validation Failed","errors":[{"message":"size must be less than 10 MB"}]}`,
			wantExit: 3, wantMsg: "GitHub rejected chart.png: Validation Failed (size must be less than 10 MB)", wantUploads: 1},
		{name: "413 too large", statuses: []int{413}, wantExit: 3, wantMsg: "GitHub rejected chart.png", wantUploads: 1},
		{name: "500 is not retried (non-idempotent POST)", statuses: []int{500}, wantExit: 1, wantMsg: "upload of chart.png failed", wantUploads: 1},
		{name: "429 is retried then succeeds", statuses: []int{429, 201}, headers: map[int]http.Header{429: {"Retry-After": {"0"}}}, wantUploads: 2, wantURL: true},
		{name: "403 with Retry-After is a rate limit, retried", statuses: []int{403, 201}, headers: map[int]http.Header{403: {"Retry-After": {"0"}}}, wantUploads: 2, wantURL: true},
		{name: "201 without url", noURL: true, wantExit: 1, wantMsg: "returned no asset URL", wantUploads: 1},
		{name: "201 with a non-https url is refused", assetURL: "http://github.com/user-attachments/assets/x", wantExit: 1, wantMsg: "invalid asset URL", wantUploads: 1},
		{name: "403 with X-RateLimit-Remaining 0 is a rate limit, not auth", statuses: []int{403},
			headers: map[int]http.Header{403: {"X-Ratelimit-Remaining": {"0"}}}, wantExit: 5, wantMsg: "rate limited", wantUploads: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			us := newUploadServer(t, tc.statuses...)
			if tc.headers != nil {
				us.headers = tc.headers
			}
			us.errorBody, us.noURL, us.assetURL = tc.errorBody, tc.noURL, tc.assetURL
			c := New("tok", "o", "r", false)
			u, err := c.UploadAttachment(context.Background(), 987654, "chart.png", "image/png", pngBytes)
			if len(us.uploads) != tc.wantUploads {
				t.Fatalf("uploads sent = %d want %d", len(us.uploads), tc.wantUploads)
			}
			if tc.wantURL {
				if err != nil || u == "" {
					t.Fatalf("want success after retry, got %q %v", u, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want error, got url %q", u)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error %q does not contain %q", err, tc.wantMsg)
			}
			exit := 1
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				exit = apiErr.ExitCode()
			}
			if exit != tc.wantExit {
				t.Fatalf("exit code %d want %d (%v)", exit, tc.wantExit, err)
			}
		})
	}
}

func TestRepositoryIDNotFound(t *testing.T) {
	us := newUploadServer(t)
	us.repoCode = 404
	_, err := New("tok", "o", "r", false).RepositoryID(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != 4 {
		t.Fatalf("want exit-4 APIError, got %v", err)
	}
	if !strings.Contains(err.Error(), "repository o/r not found") {
		t.Fatalf("message should name the repository: %v", err)
	}
}

func TestUploadAttachmentDryRunSendsNothing(t *testing.T) {
	us := newUploadServer(t)
	c := New("tok", "o", "r", false)
	c.SetDryRun(true)
	var err error
	stderr := captureStderr(t, func() {
		_, err = c.UploadAttachment(context.Background(), 987654, "chart.png", "image/png", pngBytes)
	})
	if !errors.Is(err, ErrDryRun) {
		t.Fatalf("want ErrDryRun, got %v", err)
	}
	if len(us.uploads) != 0 {
		t.Fatalf("dry-run sent %d upload(s)", len(us.uploads))
	}
	for _, want := range []string{"would upload chart.png", "12 bytes", "image/png", "o/r", "987654"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("dry-run notice %q lacks %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "PNG") {
		t.Errorf("dry-run notice must not echo binary bytes: %q", stderr)
	}
}

func TestUploadVerboseNeverPrintsToken(t *testing.T) {
	newUploadServer(t)
	const token = "ghp_SuperSecretToken1234567890"
	c := New(token, "o", "r", true)
	stderr := captureStderr(t, func() {
		id, err := c.RepositoryID(context.Background())
		if err != nil {
			t.Errorf("RepositoryID: %v", err)
			return
		}
		if _, err := c.UploadAttachment(context.Background(), id, "chart.png", "image/png", pngBytes); err != nil {
			t.Errorf("upload: %v", err)
		}
	})
	if strings.Contains(stderr, token) || strings.Contains(stderr, "SuperSecret") {
		t.Fatalf("verbose output leaked the token:\n%s", stderr)
	}
	if !strings.Contains(stderr, "Authorization: Bearer "+redactedMarker) || !strings.Contains(stderr, "→ POST") {
		t.Fatalf("verbose output should show the redacted upload request:\n%s", stderr)
	}
}
