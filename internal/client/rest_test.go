package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func mkResp(status int, hdr map[string]string) *http.Response {
	h := http.Header{}
	for k, v := range hdr {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: status, Header: h}
}

func TestIsRetryable(t *testing.T) {
	cases := []struct {
		name   string
		status int
		hdr    map[string]string
		safe   bool
		want   bool
	}{
		{"429 retried", 429, nil, true, true},
		{"429 retried for unsafe writes too", 429, nil, false, true},
		{"403 with retry-after retried", 403, map[string]string{"Retry-After": "1"}, false, true},
		{"bare 403 not retried", 403, nil, true, false},
		{"500 safe retried", 500, nil, true, true},
		{"502 write not retried (gateway may follow a commit)", 502, nil, false, false},
		{"200 not retried", 200, nil, true, false},
		{"404 not retried", 404, nil, true, false},
		{"422 not retried", 422, nil, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryable(mkResp(tc.status, tc.hdr), tc.safe); got != tc.want {
				t.Errorf("isRetryable(%d,%v)=%v want %v", tc.status, tc.safe, got, tc.want)
			}
		})
	}
}

func TestRetryDelay(t *testing.T) {
	if d := retryDelay(mkResp(429, map[string]string{"Retry-After": "5"}), 0); d != 5*time.Second {
		t.Errorf("Retry-After: got %v want 5s", d)
	}
	if d := retryDelay(mkResp(429, map[string]string{"Retry-After": "9999"}), 0); d != maxBackoff {
		t.Errorf("Retry-After cap: got %v want %v", d, maxBackoff)
	}
	reset := time.Now().Add(10 * time.Second).Unix()
	d := retryDelay(mkResp(403, map[string]string{
		"X-RateLimit-Remaining": "0",
		"X-RateLimit-Reset":     strconv.FormatInt(reset, 10),
	}), 0)
	if d < 8*time.Second || d > 11*time.Second {
		t.Errorf("X-RateLimit-Reset: got %v want ~10s", d)
	}
	for attempt, want := range map[int]time.Duration{0: time.Second, 1: 2 * time.Second, 2: 4 * time.Second} {
		if d := retryDelay(mkResp(500, nil), attempt); d != want {
			t.Errorf("backoff attempt %d: got %v want %v", attempt, d, want)
		}
	}
}

func TestCapDelay(t *testing.T) {
	if capDelay(0) != time.Second {
		t.Errorf("floor: got %v want 1s", capDelay(0))
	}
	if capDelay(2*time.Hour) != maxBackoff {
		t.Errorf("ceil: got %v want %v", capDelay(2*time.Hour), maxBackoff)
	}
	if capDelay(5*time.Second) != 5*time.Second {
		t.Errorf("passthrough: got %v want 5s", capDelay(5*time.Second))
	}
}

// withBaseURL points the client base URL at an httptest server for the test.
func withBaseURL(t *testing.T, url string) {
	old := baseURL
	baseURL = url
	t.Cleanup(func() { baseURL = old })
}

func TestDoRequestRetriesThenSucceeds(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.Header().Set("Retry-After", "0") // floored to 1s by capDelay
			w.WriteHeader(429)
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	withBaseURL(t, srv.URL)

	data, err := New("t", "o", "r", false).Get(context.Background(), "issues", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := atomic.LoadInt32(&n); got != 2 {
		t.Errorf("attempts=%d want 2 (one retry)", got)
	}
	if string(data) != `{"ok":true}` {
		t.Errorf("body=%s", data)
	}
}

func TestDoRequestBare403NoRetry(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(403)
		w.Write([]byte(`{"message":"Forbidden"}`))
	}))
	defer srv.Close()
	withBaseURL(t, srv.URL)

	if _, err := New("t", "o", "r", false).Get(context.Background(), "issues", nil); err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Errorf("attempts=%d want 1 (bare 403 not retried)", got)
	}
}

// A 403 is an auth failure (exit 2) unless GitHub marks it as a rate limit
// (X-RateLimit-Remaining: 0, or Retry-After once retries run out): exit 5.
func TestDoRequest403ExitCodes(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"bare 403 is auth", nil, 2},
		{"primary rate limit", map[string]string{"X-RateLimit-Remaining": "0"}, 5},
		{"remaining quota left is auth", map[string]string{"X-RateLimit-Remaining": "4999"}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"message":"Forbidden"}`))
			}))
			defer srv.Close()
			withBaseURL(t, srv.URL)
			_, err := New("t", "o", "r", false).Get(context.Background(), "issues", nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.ExitCode() != tc.want {
				t.Fatalf("want exit %d, got %v", tc.want, err)
			}
		})
	}
}

func TestDoRequestPost5xxNoRetry(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	withBaseURL(t, srv.URL)

	if _, err := New("t", "o", "r", false).Post(context.Background(), "issues", map[string]any{"x": 1}); err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Errorf("attempts=%d want 1 (POST 5xx not retried)", got)
	}
}

func TestDoRequestRetriesNetworkErrorForGet(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				return
			}
			conn, _, _ := hj.Hijack()
			conn.Close() // abort without a response → client sees a network error
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	withBaseURL(t, srv.URL)

	data, err := New("t", "o", "r", false).Get(context.Background(), "issues", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := atomic.LoadInt32(&n); got != 2 {
		t.Errorf("attempts=%d want 2 (GET network error retried)", got)
	}
	if string(data) != `{"ok":true}` {
		t.Errorf("body=%s", data)
	}
}

func TestDoRequestPostNetworkErrorNoRetry(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, _ := hj.Hijack()
			conn.Close()
		}
	}))
	defer srv.Close()
	withBaseURL(t, srv.URL)

	if _, err := New("t", "o", "r", false).Post(context.Background(), "issues", map[string]any{"x": 1}); err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Errorf("attempts=%d want 1 (POST network error not retried)", got)
	}
}

func TestDoRequestBodyResentOnRetry(t *testing.T) {
	var n int32
	bodies := make([]string, 0, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if atomic.AddInt32(&n, 1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429) // rate limit → retried for any method, incl. PATCH
			return
		}
		w.WriteHeader(200)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	withBaseURL(t, srv.URL)

	if _, err := New("t", "o", "r", false).Patch(context.Background(), "issues/1", map[string]any{"title": "x"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] || bodies[0] == "" {
		t.Errorf("body not re-sent identically across retry: %#v", bodies)
	}
}

// A failure after a 5xx or a network error (0 below) is marked: the first
// attempt may have been processed.
// After a rate limit it is not, because that attempt was rejected.
func TestDoRequestMarksUnclearRetries(t *testing.T) {
	for first, want := range map[int]bool{502: true, 0: true, 429: false, 404: false} {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			if calls == 1 {
				if first == 0 {
					panic(http.ErrAbortHandler) // drops the connection without an answer
				}
				w.WriteHeader(first)
				return
			}
			w.WriteHeader(404)
		}))
		c := New("tok", "o", "r", false)
		_, err := c.doRequest(context.Background(), http.MethodDelete, srv.URL, nil)
		srv.Close()
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 404 || apiErr.AfterUnclear != want {
			t.Errorf("first answer %d: got %+v, want a 404 with AfterUnclear=%v", first, err, want)
		}
	}
}
