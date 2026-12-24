package commands

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestIterationsCurrent(t *testing.T) {
	day := func(offset int) string { return time.Now().AddDate(0, 0, offset).Format(time.DateOnly) }
	field := func(iterations string) string {
		return `{"name":"Sprint","configuration":{"iterations":[` + iterations + `],"completedIterations":[]}}`
	}
	future := fmt.Sprintf(`{"id":"i_2","title":"Next","startDate":%q,"duration":14}`, day(3))
	running := fmt.Sprintf(`{"id":"i_1","title":"Running","startDate":%q,"duration":14}`, day(-4))
	for name, tt := range map[string]struct{ fields, want string }{
		"only a future one": {field(future), "null"},
		"future one first":  {field(future + "," + running), "Running"},
		"second field":      {field(future) + "," + field(running), "Running"},
	} {
		t.Run(name, func(t *testing.T) {
			serve(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"data":{"organization":{"projectV2":{"fields":{"nodes":[`+tt.fields+`]}}}}}`)
			})
			out, stderr, err := runGxBoth(t, "iterations", "current", "--project-number", "3")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, tt.want) || strings.Contains(out, "Next") {
				t.Errorf("got %s", out)
			}
			if note := strings.Contains(stderr, "no active iteration"); note != (tt.want == "null") {
				t.Errorf("note = %v: %s", note, stderr)
			}
		})
	}
}

// The first and the last day count in the local calendar, also just after
// midnight and late in the evening.
func TestIterationOnUsesLocalDates(t *testing.T) {
	list := []iteration{{ID: "a", StartDate: "2030-03-04", Duration: 7}, {ID: "b", StartDate: "2030-03-11", Duration: 7}}
	for _, zone := range []*time.Location{time.FixedZone("east", 9*3600), time.UTC, time.FixedZone("west", -9*3600)} {
		for when, want := range map[string]string{
			"2030-03-03 23:59": "", "2030-03-04 00:01": "a", "2030-03-10 23:59": "a",
			"2030-03-11 00:01": "b", "2030-03-17 23:59": "b", "2030-03-18 00:01": "",
		} {
			now, err := time.ParseInLocation("2006-01-02 15:04", when, zone)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if it := iterationOn(now, list); it != nil {
				got = it.ID
			}
			if got != want {
				t.Errorf("%s %s: got %q, want %q", when, zone, got, want)
			}
		}
	}
}
