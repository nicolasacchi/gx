package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

func TestOverviewSurfacesBugErrorAndEmptyMilestones(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/milestones"):
			w.Write([]byte(`[]`))
		case r.URL.Query().Get("labels") == "type:bug":
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"nope"}`))
		default:
			w.Write([]byte(`[{"number":1}]`))
		}
	}))
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	t.Cleanup(func() { restore(); srv.Close() })

	out, err := runGx(t, "overview", "--json", "--token", "t", "--owner", "o", "--repo", "r")
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("bad json %q: %v", out, err)
	}
	if _, ok := got["open_bugs_error"]; !ok {
		t.Errorf("open_bugs_error missing: %s", out)
	}
	if _, ok := got["open_bugs"]; ok {
		t.Errorf("open_bugs must be absent when its request failed: %s", out)
	}
	if string(got["milestones"]) != "[]" {
		t.Errorf("milestones = %s, want []", got["milestones"])
	}
}
