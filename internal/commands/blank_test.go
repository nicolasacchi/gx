package commands

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

// A blank value, as an unset shell variable gives, stops the command: left out,
// it would make the command act on more than was asked, or on something else.
func TestBlankValuesAreRefused(t *testing.T) {
	for _, tc := range []struct {
		flag string
		args []string
	}{
		{"--milestone", []string{"bulk", "close", "--label", "a", "--milestone", "", "--yes"}},
		{"--milestone", []string{"bulk", "close", "--label", "a", "--milestone", " ", "--yes"}},
		{"--label", []string{"bulk", "close", "--label", "a", "--label", "", "--yes"}},
		{"--label", []string{"bulk", "close", "--label", "", "--label", "a", "--yes"}},
		{"--label", []string{"bulk", "close", "--label", "a,", "--yes"}},
		{"--label", []string{"bulk", "close", "--milestone", "v2.1", "--label", " ", "--yes"}},
		{"--label", []string{"bulk", "close", "--label", "a", "--label", "", "--dry-run"}},
		{"--milestone", []string{"bulk", "edit", "--label", "a", "--milestone", "", "--add-label", "x", "--yes"}},
		{"--label", []string{"bulk", "edit", "--label", "a", "--label", "", "--add-label", "x", "--yes"}},
		{"--add-label", []string{"bulk", "edit", "--label", "a", "--add-label", "x", "--add-label", "", "--yes"}},
		{"--remove-label", []string{"bulk", "edit", "--label", "a", "--remove-label", "x,", "--yes"}},
		{"--label", []string{"issues", "list", "--label", "a", "--label", ""}},
		{"--label", []string{"search", "--label", "a", "--label", ""}},
		{"--label", []string{"issues", "create", "--title", "t", "--label", "a", "--label", ""}},
		{"--type", []string{"issues", "create", "--title", "t", "--type", " "}},
		{"--title", []string{"issues", "create", "--title", " "}},
		{"--body", []string{"issues", "create", "--title", "t", "--body", ""}},
		{"--body-file", []string{"issues", "create", "--title", "t", "--body-file", ""}},
		{"--value", []string{"issues", "create", "--title", "t", "--project-number", "3", "--field", "External Key", "--value", ""}},
		{"--add-label", []string{"issues", "edit", "1", "--add-label", "a", "--add-label", ""}},
		{"--remove-label", []string{"issues", "edit", "1", "--remove-label", "a,"}},
		{"--assignee", []string{"issues", "edit", "1", "--assignee", "alice", "--assignee", ""}},
		{"--body", []string{"issues", "edit", "1", "--body", "", "--attach", "testdata/chart.png"}},
		{"--body", []string{"comments", "edit", "555", "--body", "", "--attach", "testdata/chart.png"}},
		{"--label", []string{"sub-issues", "add", "1", "--title", "t", "--label", "a", "--label", ""}},
		{"--value", []string{"items", "set", "1", "--project-number", "3", "--field", "External Key", "--value", ""}},
		{"--value", []string{"items", "set", "1", "--project-number", "3", "--status", "Backlog", "--field", "External Key", "--value", " "}},
		{"--repo", []string{"issues", "close", "1", "--repo", ""}},
		{"--owner", []string{"issues", "close", "1", "--owner", ""}},
		{"--project", []string{"issues", "close", "1", "--project", ""}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Setenv("GX_OWNER", "acme")
			t.Setenv("GX_REPO", "webapp")
			writes := recordWrites(t, nil)
			_, _, err := runGxBoth(t, tc.args...)
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 {
				t.Fatalf("err = %v, want a validation error (exit 3)", err)
			}
			if !strings.HasPrefix(err.Error(), tc.flag+" has a blank value") || !strings.Contains(err.Error(), "shell variable") {
				t.Errorf("err = %v, want it to name %s and the shell variable", err, tc.flag)
			}
			if len(*writes) != 0 {
				t.Errorf("sent %v", *writes)
			}
		})
	}
}

// A file without text, as a failed generator leaves, must not replace the text
// that is there, also when attachments would fill the new body.
func TestEditKeepsTheTextWhenTheFileIsEmpty(t *testing.T) {
	for _, content := range []string{"", "\n"} {
		file := writeFile(t, t.TempDir(), "report.md", content)
		for _, command := range [][]string{
			{"issues", "edit", "1", "--body-file", file},
			{"comments", "edit", "555", "--file", file},
		} {
			for _, extra := range [][]string{nil, {"--attach", "testdata/chart.png"}, {"--upload-local-images"}} {
				args := slices.Concat(command, extra)
				t.Run(fmt.Sprintf("%q %v", content, args), func(t *testing.T) {
					t.Setenv("GX_OWNER", "acme")
					t.Setenv("GX_REPO", "webapp")
					writes := recordWrites(t, nil)
					_, _, err := runGxBoth(t, args...)
					if exitCodeOf(err) != 3 || !strings.Contains(err.Error(), "the new body is empty") {
						t.Errorf("err = %v, want the empty body refused (exit 3)", err)
					}
					if len(*writes) != 0 {
						t.Errorf("sent %v", *writes)
					}
				})
			}
		}
	}
}

func TestLabelsThatAreNotBlankPass(t *testing.T) {
	writes := recordWrites(t, nil)
	if _, _, err := runGxBoth(t, "issues", "create", "--title", "t", "--label", "a, b", "--label", "c"); err != nil {
		t.Fatal(err)
	}
	if len(*writes) != 1 || !strings.Contains((*writes)[0], `"labels":["a"," b","c"]`) {
		t.Errorf("sent %v", *writes)
	}
}

// missingParent answers the node id lookup of issue 999 as GitHub does for an
// issue that does not exist.
func missingParent(w http.ResponseWriter, document string) bool {
	if !strings.Contains(document, "issue(number: 999)") {
		return false
	}
	io.WriteString(w, `{"data":{"repository":{"issue":null}},"errors":[{"type":"NOT_FOUND","message":"no issue 999"}]}`)
	return true
}

// A wrong name is found before the first write, with and without --dry-run.
func TestLookupsComeBeforeTheFirstWrite(t *testing.T) {
	create := []string{"issues", "create", "--title", "t", "--project-number", "3"}
	for _, args := range [][]string{
		append(create, "--status", "Wrong"),
		append(create, "--priority", "Wrong"),
		append(create, "--iteration", "Wrong"),
		append(create, "--field", "Wrong", "--value", "x"),
		append(create, "--field", "Target date", "--value", "soon"),
		append(create, "--status", "Wrong", "--attach", "testdata/chart.png"),
		{"issues", "create", "--title", "t", "--parent", "999"},
		{"sub-issues", "add", "999", "--title", "t"},
		{"items", "set", "1", "--project-number", "3", "--status", "Backlog", "--field", "Component", "--value", "Wrong"},
		{"items", "set", "1", "--project-number", "3", "--status", "Backlog", "--field", "Component"},
	} {
		for _, dry := range []bool{false, true} {
			if dry {
				args = append(args[:len(args):len(args)], "--dry-run")
			}
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				writes := recordWrites(t, missingParent)
				_, stderr, err := runGxBoth(t, args...)
				if err == nil || errors.Is(err, client.ErrDryRun) {
					t.Errorf("err = %v, want the wrong name reported", err)
				}
				if len(*writes) != 0 || strings.Contains(stderr, "would") {
					t.Errorf("sent %v, stderr %s", *writes, stderr)
				}
			})
		}
	}
}

// failOn makes the named mutation fail.
func failOn(mutation string) func(http.ResponseWriter, string) bool {
	return func(w http.ResponseWriter, document string) bool {
		if !strings.Contains(document, mutation) {
			return false
		}
		io.WriteString(w, `{"data":null,"errors":[{"type":"FORBIDDEN","message":"no access"}]}`)
		return true
	}
}

func TestFailureAfterTheCreateNamesTheIssue(t *testing.T) {
	for _, tc := range []struct {
		fail string
		args []string
		out  string // still on stdout
	}{
		{"addSubIssue", []string{"issues", "create", "--title", "t", "--parent", "1", "--json"}, "1001"},
		{"addProjectV2ItemById", []string{"issues", "create", "--title", "t", "--project-number", "3", "--json"}, "1001"},
		{"updateProjectV2ItemFieldValue", []string{"issues", "create", "--title", "t", "--project-number", "3", "--status", "Backlog", "--json"}, "1001"},
		{"addSubIssue", []string{"sub-issues", "add", "1", "--title", "t"}, ""},
	} {
		t.Run(tc.fail+" "+tc.args[0], func(t *testing.T) {
			recordWrites(t, failOn(tc.fail))
			out, _, err := runGxBoth(t, tc.args...)
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || apiErr.ExitCode() != 2 || !strings.Contains(err.Error(), "issue #1001 was created") {
				t.Errorf("err = %v, want exit 2 and the number of the new issue", err)
			}
			if !strings.Contains(out, tc.out) {
				t.Errorf("stdout = %q", out)
			}
		})
	}
}

// TestExecuteProcess is not a test: it is gx, run by TestExecutePrintsTheWholeError.
func TestExecuteProcess(t *testing.T) {
	if os.Getenv("GX_TEST_EXECUTE") == "" {
		t.Skip("helper process")
	}
	recordWrites(t, failOn("addSubIssue"))
	rootCmd.SetArgs(baseArgs("sub-issues", "add", "1", "--title", "t"))
	_ = Execute()
}

// The number of the new issue must reach the terminal, not only the error value.
func TestExecutePrintsTheWholeError(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestExecuteProcess$")
	cmd.Env = append(os.Environ(), "GX_TEST_EXECUTE=1")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(out), "issue #1001 was created") {
		t.Errorf("err = %v, output:\n%s", err, out)
	}
}

func TestDryRunSaysThatMoreWritesMayFollow(t *testing.T) {
	for _, args := range [][]string{
		{"issues", "edit", "5", "--title", "X", "--add-label", "y", "--dry-run"},
		{"items", "set", "5", "--project-number", "3", "--status", "Backlog", "--points", "1", "--dry-run"},
		{"issues", "edit", "5", "--body", "b", "--attach", "testdata/chart.png", "--dry-run"},
	} {
		recordWrites(t, nil)
		_, stderr, err := runGxBoth(t, args...)
		if !errors.Is(err, client.ErrDryRun) || !strings.Contains(stderr, "may send more") {
			t.Errorf("%v: err = %v, stderr = %s", args, err, stderr)
		}
	}
	// This one shows every write.
	recordWrites(t, nil)
	_, stderr, _ := runGxBoth(t, "artifacts", "create", "5", "https://example.com/a", "https://example.com/b", "--dry-run")
	if strings.Contains(stderr, "may send more") {
		t.Errorf("stderr = %s", stderr)
	}
}
