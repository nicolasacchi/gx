package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A transferred issue answers 301. net/http would repeat the write as a GET on
// the new address, get a 200 and make it look applied.
func TestWriteIsNotTurnedIntoGetByRedirect(t *testing.T) {
	for _, method := range []string{"POST", "PATCH", "PUT", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			var seen []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.Method+" "+r.URL.Path)
				if strings.HasPrefix(r.URL.Path, "/repos/") {
					w.Header().Set("Location", "/repositories/9/issues/7")
					w.WriteHeader(http.StatusMovedPermanently)
					return
				}
				io.WriteString(w, `{"number":7}`)
			}))
			defer srv.Close()
			defer OverrideEndpoints(srv.URL, srv.URL)()

			_, err := New("t", "o", "r", false).doRequest(context.Background(), method, srv.URL+"/repos/o/r/issues/1", map[string]any{"state": "closed"})
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || !strings.Contains(err.Error(), "/repositories/9/issues/7") {
				t.Fatalf("want a validation error naming the new address, got %v", err)
			}
			if len(seen) != 1 {
				t.Errorf("requests = %v, want only the first", seen)
			}
		})
	}
}

// Reads follow a 301, and a 307 (renamed repository) repeats the write as is.
func TestRedirectsThatKeepTheMethodAreFollowed(t *testing.T) {
	for _, tc := range []struct {
		method string
		status int
	}{{"GET", 301}, {"PATCH", 307}} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/old" {
				http.Redirect(w, r, "/new", tc.status)
				return
			}
			b, _ := io.ReadAll(r.Body)
			got = r.Method + " " + string(b)
			io.WriteString(w, `{}`)
		}))
		var body any
		want := tc.method + " "
		if tc.method != "GET" {
			body, want = map[string]any{"a": 1}, want+`{"a":1}`
		}
		if _, err := New("t", "o", "r", false).doRequest(context.Background(), tc.method, srv.URL+"/old", body); err != nil {
			t.Errorf("%s %d: %v", tc.method, tc.status, err)
		}
		if got != want {
			t.Errorf("%s %d arrived as %q, want %q", tc.method, tc.status, got, want)
		}
		srv.Close()
	}
}

func TestEveryJSONBodyHasItsContentType(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Content-Type")
	}))
	defer srv.Close()
	defer OverrideEndpoints(srv.URL, srv.URL)()
	if _, err := New("t", "o", "r", false).Put(context.Background(), "issues/1/lock", map[string]any{"lock_reason": "resolved"}); err != nil {
		t.Fatal(err)
	}
	if got != "application/json" {
		t.Errorf("PUT Content-Type = %q", got)
	}
}

func TestStringUsesOnlyGraphQLEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"a \"b\" \\ <c>\n\té":  `"a \"b\" \\ <c>\n\té"`,
		"bell\a tab\v nul\x00": `"bell\u0007 tab\u000b nul\u0000"`,
		"flag \U000e0067":      "\"flag \U000e0067\"",
	} {
		if got := String(in); got != want {
			t.Errorf("String(%q) = %s, want %s", in, got, want)
		}
	}
}
