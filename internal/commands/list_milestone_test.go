package commands

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

// The issue list takes a milestone number, "none" or "*"; a title is refused.
func TestIssuesListMilestone(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/issues") {
			sent = append(sent, r.URL.Query().Get("milestone"))
		}
		restHandler(w, r)
	}))
	defer srv.Close()
	defer client.OverrideEndpoints(srv.URL, srv.URL)()

	for value, want := range map[string]string{"v2.1": "7", "closed epic": "8", "none": "none", "*": "*", "7": "7"} {
		sent = nil
		if _, err := runGx(t, "issues", "list", "--token", "x", "--owner", "o", "--repo", "r", "--milestone", value); err != nil {
			t.Errorf("--milestone %q: %v", value, err)
		}
		if len(sent) == 0 || sent[0] != want {
			t.Errorf("--milestone %q sent %v, want %q", value, sent, want)
		}
	}
	sent = nil
	if _, err := runGx(t, "issues", "list", "--token", "x", "--owner", "o", "--repo", "r", "--milestone", "nope"); err == nil || len(sent) != 0 {
		t.Errorf("an unknown title must stop before the list: err %v, sent %v", err, sent)
	}
}
