package commands

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

// dryRunPositions places the global --dry-run flag before the command group,
// between the group and the verb, and after the verb. Cobra parses persistent
// flags in any of these positions; each must stop at the dry-run guard.
var dryRunPositions = []struct {
	name  string
	place func(invocation []string) []string
}{
	{"before the subcommand", func(c []string) []string { return append([]string{"--dry-run"}, c...) }},
	{"before the subcommand, =true", func(c []string) []string { return append([]string{"--dry-run=true"}, c...) }},
	{"between group and verb", func(c []string) []string {
		return append([]string{c[0], "--dry-run"}, c[1:]...)
	}},
	{"after the subcommand", func(c []string) []string { return append(append([]string{}, c...), "--dry-run") }},
}

// TestDryRunHonouredInEveryPosition is the regression test for the 17 Dec 2026
// report that `gx --dry-run items set <N> --project-number 3 --status Draft`
// applied the change. Every mutating command must send nothing whatever the
// position of --dry-run.
func TestDryRunHonouredInEveryPosition(t *testing.T) {
	rec := newRecordingServer(t)
	for _, inv := range mutatingInvocations {
		for _, pos := range dryRunPositions {
			inv, pos := inv, pos
			t.Run(strings.Join(inv[:2], " ")+"/"+pos.name, func(t *testing.T) {
				args := append(pos.place(inv), "--token", "t", "--owner", "o", "--repo", "r")
				var err error
				stderr := captureStderr(func() { _, err = runGx(t, args...) })
				switch {
				case errors.Is(err, client.ErrDryRun):
				case err == nil && strings.Contains(stderr, "--dry-run:"):
				default:
					t.Fatalf("%v: did not stop at the dry-run guard: err=%v stderr=%q", args, err, stderr)
				}
			})
		}
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.writes) != 0 {
		t.Fatalf("--dry-run sent %d write(s):\n%s", len(rec.writes), strings.Join(rec.writes, "\n"))
	}
}

// itemsSetServer answers the reads `items set` makes against a project whose
// Status field has a Draft option, and counts updateProjectV2ItemFieldValue
// mutations that reach it.
func itemsSetServer(t *testing.T) *int {
	t.Helper()
	var mu sync.Mutex
	updates := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		switch {
		case strings.Contains(q, "updateProjectV2ItemFieldValue"):
			mu.Lock()
			updates++
			mu.Unlock()
			io.WriteString(w, `{"data":{"updateProjectV2ItemFieldValue":{"projectV2Item":{"id":"ITEM_1"}}}}`)
		case strings.Contains(q, "fields(first:"):
			io.WriteString(w, `{"data":{"organization":{"projectV2":{"fields":{"nodes":[`+
				`{"id":"f_status","name":"Status","dataType":"SINGLE_SELECT","options":[{"id":"o_draft","name":"Draft"},{"id":"o_back","name":"Backlog"}]}]}}}}}`)
		case strings.Contains(q, "projectItems(first:"):
			io.WriteString(w, `{"data":{"node":{"projectItems":{"nodes":[{"id":"ITEM_1","project":{"id":"PROJ_3"}}]}}}}`)
		case strings.Contains(q, "projectV2(number:"):
			io.WriteString(w, `{"data":{"organization":{"projectV2":{"id":"PROJ_3"}}}}`)
		case strings.Contains(q, "issue(number:"):
			io.WriteString(w, `{"data":{"repository":{"issue":{"id":"ISSUE_1"}}}}`)
		default:
			t.Errorf("unrouted request: %s %s %s", r.Method, r.URL.Path, q)
			io.WriteString(w, `{}`)
		}
	}))
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	t.Cleanup(func() { restore(); srv.Close() })
	return &updates
}

// TestItemsSetDryRunExactReport replays the exact command from the report, with
// --dry-run before and after the subcommand, and checks the control run without
// --dry-run does send the mutation (so the assertion is not vacuous).
func TestItemsSetDryRunExactReport(t *testing.T) {
	base := []string{"items", "set", "16745", "--project-number", "3", "--status", "Draft",
		"--token", "t", "--owner", "1000farmacie", "--repo", "1000farmacie"}
	cases := []struct {
		name       string
		args       []string
		wantUpdate int
	}{
		{"global flag before the subcommand", append([]string{"--dry-run"}, base...), 0},
		{"flag after the subcommand", append(append([]string{}, base...), "--dry-run"), 0},
		{"control: no --dry-run applies", base, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			updates := itemsSetServer(t)
			var err error
			stderr := captureStderr(func() { _, err = runGx(t, tc.args...) })
			if *updates != tc.wantUpdate {
				t.Fatalf("updateProjectV2ItemFieldValue reached the server %d time(s), want %d (stderr=%q)", *updates, tc.wantUpdate, stderr)
			}
			if tc.wantUpdate == 0 {
				if !errors.Is(err, client.ErrDryRun) {
					t.Fatalf("want ErrDryRun (exit 0), got %v", err)
				}
				if strings.Contains(stderr, "updated") {
					t.Fatalf("dry run claimed an update: %q", stderr)
				}
				if !strings.Contains(stderr, "--dry-run: would POST") || !strings.Contains(stderr, "o_draft") {
					t.Fatalf("dry run did not print the intended mutation: %q", stderr)
				}
				return
			}
			if err != nil {
				t.Fatalf("control run failed: %v", err)
			}
			if !strings.Contains(stderr, "updated 1 field(s) on #16745") {
				t.Fatalf("control run did not report the update: %q", stderr)
			}
		})
	}
}

// TestConfigWritesHonourDryRun covers the only local writes gx makes: config
// add/remove/use must not touch the config file under --dry-run, in any
// position.
func TestConfigWritesHonourDryRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgPath := filepath.Join(home, ".config", "gx", "config.toml")

	invocations := [][]string{
		{"config", "add", "p2", "--owner", "o", "--repo", "r"},
		{"config", "remove", "p1"},
		{"config", "use", "p1"},
	}
	// Seed a config so remove/use pass their validation.
	if _, err := runGx(t, "config", "add", "p1", "--owner", "o", "--repo", "r"); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	seed, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("seed config not written: %v", err)
	}
	for _, inv := range invocations {
		for _, pos := range dryRunPositions {
			var err error
			stderr := captureStderr(func() { _, err = runGx(t, pos.place(inv)...) })
			if !errors.Is(err, client.ErrDryRun) {
				t.Fatalf("%v (%s): want ErrDryRun, got %v (stderr=%q)", inv, pos.name, err, stderr)
			}
			if !strings.Contains(stderr, "--dry-run: would") {
				t.Fatalf("%v (%s): no dry-run notice: %q", inv, pos.name, stderr)
			}
			now, _ := os.ReadFile(cfgPath)
			if string(now) != string(seed) {
				t.Fatalf("%v (%s): --dry-run changed the config file:\n%s", inv, pos.name, now)
			}
		}
	}
	// A dry run still validates: a missing project is an error, not a preview.
	if _, err := runGx(t, "--dry-run", "config", "use", "nope"); err == nil || errors.Is(err, client.ErrDryRun) {
		t.Fatalf("dry-run config use of a missing project should fail validation, got %v", err)
	}
}
