package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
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
		case r.URL.Query().Get("type") == "Bug":
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"nope"}`))
		default:
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"nope"}`))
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
	if string(got["open_issues_error"]) != string(got["must_do_error"]) || len(got["must_do_error"]) == 0 {
		t.Errorf("want open_issues_error and must_do_error: %s", out)
	}
	if string(got["milestones"]) != "[]" {
		t.Errorf("milestones = %s, want []", got["milestones"])
	}
}

func TestOverviewCounts(t *testing.T) {
	cases := []struct {
		name    string
		graphql string
		bugs    int // -1: the repository has no type "Bug"
		want    map[string]string
	}{
		{
			"counts", `{"issues":{"totalCount":500},"label":{"issues":{"totalCount":7}}}`, 230,
			// Every tenth item is a pull request.
			map[string]string{"open_issues": "500", "must_do_count": "7", "open_bugs": "207"},
		},
		{
			"zero is a count", `{"issues":{"totalCount":0},"label":{"issues":{"totalCount":0}}}`, 0,
			map[string]string{"open_issues": "0", "must_do_count": "0", "open_bugs": "0"},
		},
		{
			"no label and no type", `{"issues":{"totalCount":3},"label":null}`, -1,
			map[string]string{
				"open_issues": "3", "must_do_count": "null", "open_bugs": "null",
				"must_do_reason":   `"the repository has no label \"must-do\""`,
				"open_bugs_reason": `"the repository has no issue type \"Bug\""`,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				switch {
				case r.Method == http.MethodPost:
					fmt.Fprintf(w, `{"data":{"repository":%s}}`, tc.graphql)
				case strings.HasSuffix(r.URL.Path, "/milestones"):
					w.Write([]byte(`[]`))
				case q.Get("type") != "Bug" || q.Get("state") != "open":
					t.Errorf("unexpected request %s", r.URL)
				case tc.bugs < 0:
					w.WriteHeader(http.StatusUnprocessableEntity)
					w.Write([]byte(`{"message":"Validation Failed","errors":[{"value":"Bug","resource":"Issue","field":"type","code":"invalid"}]}`))
				default:
					page, _ := strconv.Atoi(q.Get("page"))
					per, _ := strconv.Atoi(q.Get("per_page"))
					items := []string{}
					for n := (page-1)*per + 1; n <= min(page*per, tc.bugs); n++ {
						pr := ""
						if n%10 == 0 {
							pr = `,"pull_request":{"url":"u"}`
						}
						items = append(items, fmt.Sprintf(`{"number":%d%s}`, n, pr))
					}
					fmt.Fprintf(w, "[%s]", strings.Join(items, ","))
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
			for _, k := range []string{"open_issues", "must_do_count", "must_do_reason", "open_bugs", "open_bugs_reason"} {
				if string(got[k]) != tc.want[k] {
					t.Errorf("%s = %s, want %s", k, got[k], tc.want[k])
				}
			}
			for k := range got {
				if strings.HasSuffix(k, "_error") {
					t.Errorf("unexpected %s: %s", k, got[k])
				}
			}
		})
	}
}
