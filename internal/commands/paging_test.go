package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

// serve points gx at a test server until the test ends.
func serve(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	t.Cleanup(func() { restore(); srv.Close() })
}

// runGxBoth is runGx with stderr captured too.
func runGxBoth(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	f, ferr := os.CreateTemp(t.TempDir(), "stderr")
	if ferr != nil {
		t.Fatal(ferr)
	}
	old := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = old }()
	stdout, err = runGx(t, baseArgs(args...)...)
	b, _ := os.ReadFile(f.Name())
	return stdout, string(b), err
}

func rowsOf(t *testing.T, out string) []map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("output is not a JSON array: %v\n%s", err, out)
	}
	return rows
}

// restPage renders rows n of 1..total for the page asked, with GitHub's cap of
// 100 per page and its default of 30.
func restPage(r *http.Request, total int, row func(n int) string) string {
	per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if per <= 0 {
		per = 30
	}
	per = min(per, 100)
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	items := []string{}
	for n := (page-1)*per + 1; n <= page*per && n <= total; n++ {
		items = append(items, row(n))
	}
	return "[" + strings.Join(items, ",") + "]"
}

// linkNext sends GitHub's Link header, with a cursor, when rows remain after
// the page asked.
func linkNext(w http.ResponseWriter, r *http.Request, total int) {
	q := r.URL.Query()
	per, _ := strconv.Atoi(q.Get("per_page"))
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	if page*per < total {
		q.Set("page", strconv.Itoa(page+1))
		q.Set("after", "cursor+"+strconv.Itoa(page*per))
		w.Header().Set("Link", fmt.Sprintf(`<https://api.example.com/?page=1>; rel="prev", <https://api.example.com/repositories/1/issues?%s>; rel="next"`, q.Encode()))
	}
}

// Issue lists reach the end of a long list, half of it pull requests. Like
// GitHub, the server refuses a page number past 10,000 rows without the cursor.
func TestIssueListsReadEveryPage(t *testing.T) {
	const total = 10_600
	closed := 0
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			closed++
			_, _ = io.WriteString(w, "{}")
			return
		}
		q := r.URL.Query()
		per, _ := strconv.Atoi(q.Get("per_page"))
		page, _ := strconv.Atoi(q.Get("page"))
		if page*per >= 10_000 && q.Get("after") != "cursor+"+strconv.Itoa((page-1)*per) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"message":"Pagination with the page parameter is not supported for large datasets"}`)
			return
		}
		if q.Get("state") == "" || q.Get("milestone")+q.Get("labels") == "" {
			t.Errorf("page %d lost the filters: %s", page, r.URL.RawQuery)
		}
		linkNext(w, r, total)
		_, _ = io.WriteString(w, restPage(r, total, func(n int) string {
			if n%2 == 0 {
				return fmt.Sprintf(`{"number":%d,"title":"t","pull_request":{"url":"u"}}`, n)
			}
			return fmt.Sprintf(`{"number":%d,"title":"t"}`, n)
		}))
	})
	for _, args := range [][]string{{"issues", "list", "--state", "all", "--label", "x"}, {"milestones", "issues", "7"}} {
		out, _, err := runGxBoth(t, append(args, "--limit", "0")...)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(rowsOf(t, out)); got != total/2 {
			t.Errorf("%v: %d rows, want %d", args, got, total/2)
		}
	}
	_, stderr, err := runGxBoth(t, "bulk", "close", "--label", "x", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%d issues match", total/2); !strings.Contains(stderr, want) || closed != 0 {
		t.Errorf("bulk close: want %q and no write, got %d writes: %s", want, closed, stderr)
	}
}

// Half of the rows are pull requests: the note is about issues, not rows.
func TestIssueListsSayWhenTheLimitCutsThem(t *testing.T) {
	const total = 230 // 115 issues, the last row is a pull request
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		linkNext(w, r, total)
		_, _ = io.WriteString(w, restPage(r, total, func(n int) string {
			if n%2 == 0 {
				return fmt.Sprintf(`{"number":%d,"title":"t","pull_request":{"url":"u"}}`, n)
			}
			return fmt.Sprintf(`{"number":%d,"title":"t"}`, n)
		}))
	})
	for _, list := range [][]string{{"issues", "list"}, {"milestones", "issues", "7"}} {
		for _, tt := range []struct {
			limit string
			want  int
			cut   bool
		}{{"50", 50, true}, {"100", 100, true}, {"114", 114, true}, {"115", 115, false}, {"0", 115, false}} {
			out, stderr, err := runGxBoth(t, append(list[:len(list):len(list)], "--limit", tt.limit)...)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(rowsOf(t, out)); got != tt.want {
				t.Errorf("%v --limit %s: %d rows, want %d", list, tt.limit, got, tt.want)
			}
			if cut := strings.Contains(stderr, "there are more"); cut != tt.cut {
				t.Errorf("%v --limit %s: note about more issues = %v, want %v: %s", list, tt.limit, cut, tt.cut, stderr)
			}
		}
	}
}

func TestBoardListPages(t *testing.T) {
	const total = 130
	firstProjects := regexp.MustCompile(`projectsV2\(first: (\d+)`)
	after := regexp.MustCompile(`projectsV2\(first: \d+, after: "(\d+)"`)
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := graphqlQuery(r)
		_, _ = fmt.Fprintf(w, `{"data":{"organization":{"projectsV2":%s}}}`,
			connection(total, submatch(firstProjects, q), submatch(after, q), func(n int) string {
				return fmt.Sprintf(`{"number":%d,"title":"p"}`, n)
			}))
	})
	for _, tt := range []struct {
		limit string
		want  int
		cut   bool
	}{{"50", 50, true}, {"120", 120, true}, {"130", total, false}, {"0", total, false}} {
		out, stderr, err := runGxBoth(t, "board", "list", "--limit", tt.limit)
		if err != nil {
			t.Fatal(err)
		}
		rows := rowsOf(t, out)
		if len(rows) != tt.want || rows[len(rows)-1]["number"] != float64(tt.want) {
			t.Errorf("--limit %s: %d projects, want %d", tt.limit, len(rows), tt.want)
		}
		if cut := strings.Contains(stderr, "there are more"); cut != tt.cut {
			t.Errorf("--limit %s: note = %v, want %v: %s", tt.limit, cut, tt.cut, stderr)
		}
	}
}

func TestRestListsPage(t *testing.T) {
	const total = 230
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, restPage(r, total, func(n int) string {
			return fmt.Sprintf(`{"id":%d,"number":%d,"name":"n%d","title":"t"}`, n, n, n)
		}))
	})
	for _, list := range [][]string{{"labels", "list"}, {"milestones", "list"}, {"comments", "list", "7"}} {
		for _, tt := range []struct {
			limit string
			want  int
			cut   bool
		}{{"", 50, true}, {"0", total, false}, {"100", 100, true}, {"150", 150, true}, {"230", total, false}, {"500", total, false}} {
			args := list
			if tt.limit != "" {
				args = append(append([]string{}, list...), "--limit", tt.limit)
			}
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				out, stderr, err := runGxBoth(t, args...)
				if err != nil {
					t.Fatal(err)
				}
				if got := len(rowsOf(t, out)); got != tt.want {
					t.Errorf("rows = %d, want %d", got, tt.want)
				}
				if cut := strings.Contains(stderr, "there are more"); cut != tt.cut {
					t.Errorf("note about more rows = %v, want %v: %s", cut, tt.cut, stderr)
				}
			})
		}
	}
}

var (
	firstArg    = regexp.MustCompile(`timelineItems\(first: (\d+)`)
	closedAfter = regexp.MustCompile(`closedByPullRequestsReferences\(first: \d+, after: "(\d+)"`)
	eventAfter  = regexp.MustCompile(`timelineItems\(first: \d+, after: "(\d+)"`)
)

func submatch(re *regexp.Regexp, s string) int {
	n := 0
	if m := re.FindStringSubmatch(s); m != nil {
		n, _ = strconv.Atoi(m[1])
	}
	return n
}

// connection renders one page of a GraphQL connection of total nodes, whose
// cursors are plain offsets.
func connection(total, first, after int, node func(n int) string) string {
	first = min(first, 100)
	nodes := []string{}
	n := after
	for ; n < total && n < after+first; n++ {
		nodes = append(nodes, node(n+1))
	}
	cursor := "null"
	if len(nodes) > 0 {
		cursor = strconv.Quote(strconv.Itoa(n))
	}
	return fmt.Sprintf(`{"pageInfo":{"hasNextPage":%v,"endCursor":%s},"nodes":[%s]}`, n < total && first > 0, cursor, strings.Join(nodes, ","))
}

func graphqlQuery(r *http.Request) string {
	var body struct{ Query string }
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body.Query
}

func TestIssuesTimelinePages(t *testing.T) {
	const total = 230
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := graphqlQuery(r)
		_, _ = fmt.Fprintf(w, `{"data":{"repository":{"issue":{"timelineItems":%s}}}}`,
			connection(total, submatch(firstArg, q), submatch(eventAfter, q), func(n int) string {
				return fmt.Sprintf(`{"__typename":"LabeledEvent","label":{"name":"l%d"}}`, n)
			}))
	})
	for _, tt := range []struct {
		limit string
		want  int
		cut   bool
	}{{"0", total, false}, {"50", 50, true}, {"150", 150, true}, {"230", total, false}} {
		out, stderr, err := runGxBoth(t, "issues", "timeline", "7", "--limit", tt.limit)
		if err != nil {
			t.Fatal(err)
		}
		rows := rowsOf(t, out)
		if len(rows) != tt.want {
			t.Fatalf("--limit %s: %d events, want %d", tt.limit, len(rows), tt.want)
		}
		if last := rows[len(rows)-1]["detail"]; last != fmt.Sprintf("l%d", tt.want) {
			t.Errorf("--limit %s: last event %v", tt.limit, last)
		}
		if cut := strings.Contains(stderr, "there are more"); cut != tt.cut {
			t.Errorf("--limit %s: note about more events = %v, want %v: %s", tt.limit, cut, tt.cut, stderr)
		}
	}
}

func TestIssuesLinkedPRsPages(t *testing.T) {
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := graphqlQuery(r)
		pr := func(n int) string { return fmt.Sprintf(`{"number":%d,"title":"t","state":"OPEN"}`, n) }
		_, _ = fmt.Fprintf(w, `{"data":{"repository":{"issue":{"closedByPullRequestsReferences":%s,"timelineItems":%s}}}}`,
			connection(3, 100, submatch(closedAfter, q), pr),
			// 1..230, of which the first 200 are issues (no pull request fields)
			connection(230, submatch(firstArg, q), submatch(eventAfter, q), func(n int) string {
				if n <= 200 {
					return `{"source":{}}`
				}
				return `{"source":` + pr(n) + `}`
			}))
	})
	out, stderr, err := runGxBoth(t, "issues", "linked-prs", "7")
	if err != nil {
		t.Fatal(err)
	}
	rows := rowsOf(t, out)
	if len(rows) != 33 || rows[0]["relation"] != "closes" || rows[32]["number"] != float64(230) {
		t.Fatalf("got %d rows: %v", len(rows), rows)
	}
	if strings.Contains(stderr, "there are more") {
		t.Errorf("complete list reported as cut: %s", stderr)
	}
	out, stderr, err = runGxBoth(t, "issues", "linked-prs", "7", "--limit", "10")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(rowsOf(t, out)); got != 10 || !strings.Contains(stderr, "there are more") {
		t.Errorf("--limit 10: %d rows, stderr %s", got, stderr)
	}
}

// searchServer answers a search with total results and refuses, as GitHub
// does, every page past the first 1,000.
func searchServer(t *testing.T, total int) {
	t.Helper()
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if r.URL.Path != "/search/issues" || page*per > 1000 {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"message":"Only the first 1000 search results are available"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"total_count":%d,"items":%s}`, total, restPage(r, total, func(n int) string {
			return fmt.Sprintf(`{"number":%d,"title":"t","body":"a long text"}`, n)
		}))
	})
}

func TestSearchPages(t *testing.T) {
	for _, tt := range []struct {
		total int
		limit string
		want  int
		note  bool
	}{{270, "0", 270, false}, {270, "50", 50, false}, {270, "150", 150, false}, {1300, "0", 1000, true}, {1300, "2000", 1000, false}} {
		searchServer(t, tt.total)
		out, stderr, err := runGxBoth(t, "search", "x", "--limit", tt.limit)
		if err != nil {
			t.Fatalf("total %d, --limit %s: %v", tt.total, tt.limit, err)
		}
		if got := len(rowsOf(t, out)); got != tt.want {
			t.Errorf("total %d, --limit %s: %d rows, want %d", tt.total, tt.limit, got, tt.want)
		}
		if !strings.Contains(stderr, fmt.Sprintf("search: %d total results", tt.total)) {
			t.Errorf("total missing: %s", stderr)
		}
		if note := strings.Contains(stderr, "at most 1000"); note != tt.note {
			t.Errorf("total %d, --limit %s: note = %v: %s", tt.total, tt.limit, note, stderr)
		}
	}
}

func TestListsLeaveBodiesOut(t *testing.T) {
	for _, cmd := range [][]string{{"search", "x"}, {"issues", "list"}} {
		searchServer(t, 3)
		if cmd[0] == "issues" {
			serve(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, restPage(r, 3, func(n int) string {
					return fmt.Sprintf(`{"number":%d,"title":"t","body":"a long text"}`, n)
				}))
			})
		}
		out, stderr, err := runGxBoth(t, cmd...)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "a long text") || len(rowsOf(t, out)) != 3 || !strings.Contains(stderr, "--full") {
			t.Errorf("%v: want 3 rows without body and a note\n%s\n%s", cmd, out, stderr)
		}
		for _, extra := range [][]string{{"--full"}, {"--jq", "#.body"}} {
			out, stderr, err := runGxBoth(t, append(append([]string{}, cmd...), extra...)...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(out, "a long text") != 3 || strings.Contains(stderr, "left out") {
				t.Errorf("%v %v: want the bodies and no note\n%s\n%s", cmd, extra, out, stderr)
			}
		}
	}
}
