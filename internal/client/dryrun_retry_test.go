package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// flakyServer answers 502 for the first `fails` requests, then 200 {"ok":true}.
func flakyServer(t *testing.T, fails int32) (*atomic.Int32, func()) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) <= fails {
			w.WriteHeader(502)
			w.Write([]byte(`{"message":"bad gateway"}`))
			return
		}
		w.Write([]byte(`{"data":{"ok":true}}`))
	}))
	restore := OverrideEndpoints(srv.URL, srv.URL)
	return &hits, func() { restore(); srv.Close() }
}

func TestDryRunBlocksWritesNotReads(t *testing.T) {
	hits, done := flakyServer(t, 0)
	defer done()
	c := New("t", "o", "r", false)
	c.SetDryRun(true)
	ctx := context.Background()

	if _, err := c.Get(ctx, "issues", nil); err != nil {
		t.Fatalf("GET must run under dry-run: %v", err)
	}
	if _, err := c.GraphQL(ctx, "# c\n query { x }", nil); err != nil {
		t.Fatalf("GraphQL query must run under dry-run: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("reads should reach the server, hits=%d", hits.Load())
	}
	writes := []func() error{
		func() error { _, e := c.Post(ctx, "labels", map[string]any{"a": 1}); return e },
		func() error { _, e := c.Patch(ctx, "issues/1", nil); return e },
		func() error { _, e := c.Put(ctx, "issues/1/lock", nil); return e },
		func() error { return c.Delete(ctx, "labels/x") },
		func() error { _, e := c.DeleteBody(ctx, "issues/1/assignees", nil); return e },
		func() error { _, e := c.GraphQL(ctx, "\n  # note\n  mutation { pinIssue }", nil); return e },
	}
	for i, w := range writes {
		if err := w(); !errors.Is(err, ErrDryRun) {
			t.Fatalf("write %d: want ErrDryRun, got %v", i, err)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("no write may be sent under dry-run, hits=%d", hits.Load())
	}
}

func TestIsMutation(t *testing.T) {
	for doc, want := range map[string]bool{
		"mutation { a }":                true,
		"  \n# query\nmutation M { a }": true,
		"query { a }":                   false,
		"{ a }":                         false,
		"# mutation in comment\n{ a }":  false,
		"":                              false,
	} {
		if got := isMutation(doc); got != want {
			t.Errorf("isMutation(%q)=%v want %v", doc, got, want)
		}
	}
}

func TestGraphQLQueryRetriesOn5xx(t *testing.T) {
	hits, done := flakyServer(t, 1)
	defer done()
	if _, err := New("t", "o", "r", false).GraphQL(context.Background(), "{ x }", nil); err != nil {
		t.Fatalf("query should retry past a 502: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits=%d want 2", hits.Load())
	}
}

func TestGraphQLMutationAndPostNotRetriedOn5xx(t *testing.T) {
	hits, done := flakyServer(t, 5)
	defer done()
	c := New("t", "o", "r", false)
	if _, err := c.GraphQL(context.Background(), "mutation { a }", nil); err == nil {
		t.Fatal("expected 502 error")
	}
	if _, err := c.Post(context.Background(), "issues", nil); err == nil {
		t.Fatal("expected 502 error")
	}
	if _, err := c.Patch(context.Background(), "issues/1", nil); err == nil {
		t.Fatal("expected 502 error")
	}
	if hits.Load() != 3 {
		t.Fatalf("writes must not be retried on 5xx, hits=%d want 3", hits.Load())
	}
}

func TestExitCodes(t *testing.T) {
	cases := []struct {
		err  *APIError
		want int
	}{
		{&APIError{StatusCode: 422}, 3},
		{&APIError{StatusCode: 409}, 3},
		{&APIError{StatusCode: 404}, 4},
		{&APIError{StatusCode: 500}, 1},
		{&APIError{StatusCode: 200, GraphQLType: "NOT_FOUND"}, 4},
		{&APIError{StatusCode: 200, GraphQLType: "FORBIDDEN"}, 2},
		{&APIError{StatusCode: 200, GraphQLType: "UNAUTHORIZED"}, 2},
		{&APIError{StatusCode: 200, GraphQLType: "RATE_LIMITED"}, 5},
		{&APIError{StatusCode: 200, GraphQLType: "UNPROCESSABLE"}, 3},
		{&APIError{StatusCode: 200, GraphQLType: "SOMETHING_ELSE"}, 1},
		{&APIError{StatusCode: 200}, 1},
		{&APIError{Kind: "write_locked"}, 6},
		{&APIError{StatusCode: 403}, 2},
		{&APIError{StatusCode: 403, Kind: "rate_limited"}, 5},
	}
	for _, tc := range cases {
		if got := tc.err.ExitCode(); got != tc.want {
			t.Errorf("%+v exit=%d want %d", tc.err, got, tc.want)
		}
	}
}

func TestGraphQLErrorTypeCaptured(t *testing.T) {
	graphqlServer(t, 200, `{"errors":[{"type":"NOT_FOUND","message":"Could not resolve","path":["repository"]}]}`)
	_, err := New("t", "o", "r", false).GraphQL(context.Background(), "{x}", nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.ExitCode() != 4 {
		t.Fatalf("want exit 4 from NOT_FOUND, got %v", err)
	}
}
