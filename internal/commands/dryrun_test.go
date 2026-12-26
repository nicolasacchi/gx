package commands

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// dryRunRecorder answers generically and records every state-changing request
// (REST non-GET, or a GraphQL document that is a mutation).
type dryRunRecorder struct {
	mu     sync.Mutex
	writes []string
}

func (r *dryRunRecorder) add(s string) { r.mu.Lock(); r.writes = append(r.writes, s); r.mu.Unlock() }

func newRecordingServer(t *testing.T) *dryRunRecorder {
	t.Helper()
	rec := &dryRunRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(req.URL.Path, "/repos/") {
			if req.Method != http.MethodGet {
				rec.add(req.Method + " " + req.URL.Path)
			}
			restHandler(w, req)
			return
		}
		if strings.Contains(req.URL.Path, "user-attachments") {
			// any request to the uploads host is an upload, i.e. a write
			rec.add(req.Method + " " + req.URL.Path)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"url":"https://github.com/user-attachments/assets/x"}`)
			return
		}
		b, _ := io.ReadAll(req.Body)
		q := string(b)
		// the JSON-encoded document starts with {"query":"... ; detect a mutation operation
		if strings.Contains(q, `"query":"mutation`) || strings.Contains(q, `"query":"\n\t\tmutation`) ||
			strings.Contains(q, "mutation ") || strings.Contains(q, "mutation{") {
			rec.add("GraphQL " + q)
		}
		io.WriteString(w, `{"data":{"repository":{"id":"X","issue":{"id":"X","title":"t"},"defaultBranchRef":{"target":{"oid":"abc"}}},`+
			`"organization":{"projectV2":{"id":"X","fields":{"nodes":[`+
			`{"id":"F1","name":"Status","dataType":"SINGLE_SELECT","options":[{"id":"O1","name":"x"}]},`+
			`{"id":"F3","name":"Priority","dataType":"SINGLE_SELECT","options":[{"id":"O1","name":"x"}]},`+
			`{"id":"F4","name":"Sprint","dataType":"ITERATION","configuration":{"iterations":[{"id":"N1","title":"x"}]}},`+
			`{"id":"F2","name":"x","dataType":"SINGLE_SELECT","options":[{"id":"O1","name":"x"}]}]}}},`+
			`"node":{"project":{"number":3},"projectItems":{"nodes":[{"id":"I1","project":{"id":"X"}}]}}}}`)
	}))
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	restoreUploads := client.OverrideUploadsEndpoint(srv.URL)
	t.Cleanup(func() { restore(); restoreUploads(); srv.Close() })
	return rec
}

func leaves(c *cobra.Command, out *[]*cobra.Command) {
	for _, sub := range c.Commands() {
		if len(sub.Commands()) > 0 {
			leaves(sub, out)
		} else if sub.Runnable() {
			*out = append(*out, sub)
		}
	}
}

func resetLocalFlags(c *cobra.Command) {
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			sv.Replace(nil)
		} else {
			f.Value.Set(f.DefValue)
		}
		f.Changed = false
	})
}

// TestDryRunNeverSendsWrites walks the whole command tree under --dry-run (with
// and without --yes, with minimal and fully-populated flags) and fails if any
// state-changing request reaches the server.
func TestDryRunNeverSendsWrites(t *testing.T) {
	rec := newRecordingServer(t)
	var all []*cobra.Command
	leaves(rootCmd, &all)
	if len(all) < 30 {
		t.Fatalf("command tree walk found only %d leaves", len(all))
	}
	skip := map[string]bool{"open": true, "config": true, "completion": true, "help": true}
	stopped := map[string]bool{}
	for _, leaf := range all {
		if skip[leaf.Name()] || (leaf.HasParent() && skip[leaf.Parent().Name()]) {
			continue
		}
		path := strings.Fields(leaf.CommandPath())[1:]
		for nargs := 0; nargs <= 3; nargs++ {
			for _, yes := range []bool{false, true} {
				for _, populate := range []bool{false, true} {
					resetFlags()
					resetLocalFlags(leaf)
					args := append([]string{}, path...)
					for i := 1; i <= nargs; i++ {
						args = append(args, strconv.Itoa(i))
					}
					args = append(args, "--token", "tok", "--owner", "o", "--repo", "r", "--dry-run", "--json")
					if yes {
						args = append(args, "--yes")
					}
					leaf.Flags().VisitAll(func(f *pflag.Flag) {
						if rootCmd.PersistentFlags().Lookup(f.Name) != nil || f.Name == "help" {
							return
						}
						_, required := f.Annotations[cobra.BashCompOneRequiredFlag]
						if !required && !populate {
							return
						}
						switch f.Value.Type() {
						case "int":
							args = append(args, "--"+f.Name, "3")
						case "string", "stringSlice", "stringArray":
							args = append(args, "--"+f.Name, flagValue(leaf, f.Name))
						}
					})
					rootCmd.SetOut(io.Discard)
					rootCmd.SetErr(io.Discard)
					_, err := runGx(t, args...)
					if errors.Is(err, client.ErrDryRun) {
						stopped[leaf.CommandPath()] = true
					}
					resetLocalFlags(leaf)
				}
			}
		}
	}
	// Anti-vacuity: every known mutating leaf must actually have reached its
	// dry-run guard in at least one invocation.
	for _, want := range mutatingLeaves {
		if !stopped["gx "+want] {
			t.Errorf("mutating command %q never reached its dry-run guard (test would be vacuous for it)", want)
		}
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.writes) > 0 {
		t.Fatalf("--dry-run sent %d state-changing request(s):\n%s", len(rec.writes), strings.Join(rec.writes, "\n"))
	}
}

func TestDryRunExitsZeroOnIntendedMutation(t *testing.T) {
	rec := newRecordingServer(t)
	_, err := runGx(t, "labels", "create", "--name", "n", "--dry-run", "--token", "t", "--owner", "o", "--repo", "r")
	// root.Execute() translates ErrDryRun; the cobra-level error is the sentinel.
	if err != nil && !isDryRun(err) {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rec.writes) != 0 {
		t.Fatalf("write sent: %v", rec.writes)
	}
}

func isDryRun(err error) bool { return err != nil && strings.Contains(err.Error(), "dry-run") }

// mutatingLeaves are the state-changing leaves the generic walk can drive with
// placeholder flags; each must stop with ErrDryRun. sub-issues reorder (one of two
// flags), issues edit, comments, bulk
// and attachments upload (which needs a real file) need real values and are
// covered by TestDryRunReachesEveryMutatingCommand.
var mutatingLeaves = []string{
	"labels create", "labels delete",
	"milestones create", "milestones edit", "milestones close", "milestones reopen",
	"items add", "items add-draft", "items convert-draft", "items set", "items clear", "items archive",
	"issues create", "issues close", "issues reopen", "issues assign", "issues transfer",
	"issues develop", "issues pin", "issues unpin", "issues lock", "issues unlock",
	"sub-issues add", "sub-issues remove",
}

// flagValue returns a value that gets a flag past its command's own validation.
func flagValue(c *cobra.Command, name string) string {
	switch name {
	case "state":
		return "closed"
	case "reason", "close-reason":
		return "completed"
	case "due":
		return "2026-06-01"
	case "status", "priority", "iteration", "field", "clear-field":
		return "x"
	}
	return "x"
}

// TestDryRunReachesEveryMutatingCommand runs each mutating leaf with arguments
// valid enough to get past its own validation and asserts it stops at the
// dry-run guard (ErrDryRun, or an explicit "--dry-run:" notice for the verbs
// that gate themselves) without sending a write.
func TestDryRunReachesEveryMutatingCommand(t *testing.T) {
	rec := newRecordingServer(t)
	cases := mutatingInvocations
	for _, c := range cases {
		c := c
		t.Run(strings.Join(c[:2], " "), func(t *testing.T) {
			for _, yes := range []bool{false, true} {
				args := append(append([]string{}, c...), "--dry-run", "--token", "t", "--owner", "o", "--repo", "r")
				if yes {
					args = append(args, "--yes")
				}
				var err error
				stderr := captureStderr(func() { _, err = runGx(t, args...) })
				switch {
				case errors.Is(err, client.ErrDryRun):
				case err == nil && strings.Contains(stderr, "--dry-run:"):
				default:
					t.Fatalf("yes=%v: did not stop at dry-run guard: err=%v stderr=%q", yes, err, stderr)
				}
			}
		})
	}
	if len(rec.writes) != 0 {
		t.Fatalf("--dry-run sent writes: %v", rec.writes)
	}
}

// mutatingInvocations drives every state-changing leaf with arguments valid
// enough to get past its own validation, so it reaches its first write.
var mutatingInvocations = [][]string{
	{"labels", "create", "--name", "n"},
	{"labels", "delete", "n"},
	{"milestones", "create", "--title", "t"},
	{"milestones", "edit", "1", "--title", "t"},
	{"milestones", "close", "1"},
	{"milestones", "reopen", "1"},
	{"items", "add", "1", "--project-number", "1"},
	{"items", "add-draft", "--project-number", "1", "--title", "t"},
	{"items", "convert-draft", "1", "--project-number", "3"},
	{"items", "set", "1", "--project-number", "1", "--status", "x"},
	{"items", "clear", "1", "--project-number", "1", "--field", "x"},
	{"items", "archive", "1", "--project-number", "1"},
	{"issues", "create", "--title", "t"},
	{"issues", "edit", "1", "--title", "t"},
	{"issues", "close", "1"},
	{"issues", "reopen", "1"},
	{"issues", "assign", "1", "--user", "u"},
	{"issues", "transfer", "1", "--to-repo", "r2"},
	{"issues", "develop", "1", "--name", "b"},
	{"issues", "pin", "1"},
	{"issues", "unpin", "1"},
	{"issues", "lock", "1"},
	{"issues", "unlock", "1"},
	{"sub-issues", "add", "1", "2"},
	{"sub-issues", "remove", "1", "2"},
	{"sub-issues", "reorder", "1", "2", "--after", "3"},
	{"comments", "add", "1", "--body", "x"},
	{"comments", "edit", "1", "--body", "x"},
	{"comments", "delete", "1"},
	{"bulk", "edit", "--label", "a", "--add-label", "b"},
	{"bulk", "close", "--label", "a"},
	{"attachments", "upload", "testdata/chart.png"},
	{"artifacts", "create", "123", "testdata/body.md", "https://example.com/x"},
	{"artifacts", "create", "123", "--body", "x", "--name", "n"},
	{"artifacts", "edit", "123", "2", "--body", "x"},
	{"artifacts", "delete", "123", "2"},
	{"issues", "create", "--title", "t", "--attach", "testdata/chart.png"},
	{"issues", "edit", "1", "--attach", "testdata/chart.png"},
	{"comments", "add", "1", "--attach", "testdata/chart.png"},
	{"comments", "edit", "1", "--attach", "testdata/chart.png"},
	{"comments", "add", "1", "--file", "testdata/body.md", "--upload-local-images"},
}
