package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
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
		b, _ := io.ReadAll(req.Body)
		q := string(b)
		// the JSON-encoded document starts with {"query":"... ; detect a mutation operation
		if strings.Contains(q, `"query":"mutation`) || strings.Contains(q, `"query":"\n\t\tmutation`) ||
			strings.Contains(q, "mutation ") || strings.Contains(q, "mutation{") {
			rec.add("GraphQL " + q)
		}
		io.WriteString(w, `{"data":{"repository":{"id":"X","issue":{"id":"X"}},"organization":{"projectV2":{"id":"X"}},"node":{"projectItems":{"nodes":[]}}}}`)
	}))
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	t.Cleanup(func() { restore(); srv.Close() })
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
	for _, leaf := range all {
		if skip[leaf.Name()] || (leaf.HasParent() && skip[leaf.Parent().Name()]) {
			continue
		}
		path := strings.Fields(leaf.CommandPath())[1:]
		for _, yes := range []bool{false, true} {
			for _, populate := range []bool{false, true} {
				resetFlags()
				resetLocalFlags(leaf)
				args := append([]string{}, path...)
				args = append(args, "1", "2", "3", "--token", "tok", "--owner", "o", "--repo", "r", "--dry-run", "--json")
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
						args = append(args, "--"+f.Name, "x")
					}
				})
				rootCmd.SetArgs(args)
				rootCmd.SetOut(io.Discard)
				rootCmd.SetErr(io.Discard)
				_, _ = runGx(t, args...)
				resetLocalFlags(leaf)
			}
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
