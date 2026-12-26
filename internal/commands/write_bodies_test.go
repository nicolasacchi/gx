package commands

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

// recordWrites is newMock that also keeps every write: "METHOD /path body" for
// REST and attachment uploads, the document itself for a GraphQL mutation. respond may answer first.
func recordWrites(t *testing.T, respond func(w http.ResponseWriter, document string) bool) *[]string {
	t.Helper()
	writes := &[]string{}
	mock := smartHandler(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		if strings.Contains(r.URL.Path, "/repos/") {
			if r.Method != http.MethodGet {
				*writes = append(*writes, r.Method+" "+r.URL.Path+" "+string(b))
			}
		} else if strings.Contains(r.URL.Path, "user-attachments") {
			*writes = append(*writes, r.Method+" "+r.URL.Path)
		} else {
			var doc struct{ Query string }
			_ = json.Unmarshal(b, &doc)
			if strings.HasPrefix(doc.Query, "mutation") {
				*writes = append(*writes, doc.Query)
			}
			if respond != nil && respond(w, doc.Query) {
				return
			}
		}
		mock(w, r)
	}))
	restore := client.OverrideEndpoints(srv.URL, srv.URL)
	restoreUploads := client.OverrideUploadsEndpoint(srv.URL)
	t.Cleanup(func() { restore(); restoreUploads(); srv.Close() })
	return writes
}

// fieldsResponse answers the project-field query with the given nodes.
func fieldsResponse(nodes string) func(http.ResponseWriter, string) bool {
	return func(w http.ResponseWriter, document string) bool {
		if !strings.Contains(document, "fields(first:") {
			return false
		}
		io.WriteString(w, `{"data":{"organization":{"projectV2":{"fields":{"nodes":[`+nodes+`]}}}}}`)
		return true
	}
}

func TestWriteBodies(t *testing.T) {
	const twoSprints = `{"id":"f_a","name":"Sprint","dataType":"ITERATION","configuration":{"iterations":[{"id":"i_a","title":"One"}]}},
		{"id":"f_b","name":"Cycle","dataType":"ITERATION","configuration":{"iterations":[{"id":"i_b","title":"One"}]}}`
	const multi = `{"id":"f_m","name":"Areas","dataType":"MULTI_SELECT","options":[{"id":"o_1","name":"Web"},{"id":"o_2","name":"App"},{"id":"o_3","name":"Sea, air"}]}`
	set := func(args ...string) []string {
		return append([]string{"items", "set", "1", "--project-number", "3"}, args...)
	}
	for _, tc := range []struct {
		name    string
		fields  string // project fields, "" = those of the mock
		args    []string
		want    string // in the first write
		wantNot string
	}{
		{"close, gh spelling of the reason", "", []string{"issues", "close", "1", "--reason", "not planned"}, `"state_reason":"not_planned"`, ""},
		{"close as duplicate", "", []string{"issues", "close", "1", "--reason", "duplicate"}, `"state_reason":"duplicate"`, ""},
		{"bulk close, gh spelling", "", []string{"bulk", "close", "--label", "a", "--reason", "not planned", "--yes"}, `"state_reason":"not_planned"`, ""},
		{"reorder after", "", []string{"sub-issues", "reorder", "1", "2", "--after", "3"}, `afterId: "ISSUE_1"`, "beforeId"},
		{"reorder before", "", []string{"sub-issues", "reorder", "1", "2", "--before", "3"}, `beforeId: "ISSUE_1"`, "afterId"},
		{"draft text escapes", "", []string{"items", "add-draft", "--project-number", "3", "--title", "x\a", "--body", "y\v"}, `title: "x\u0007", body: "y\u000b"`, ""},
		{"text field escapes", "", set("--field", "External Key", "--value", "x\a"), `value: {text: "x\u0007"}`, ""},
		{"branch name escapes", "", []string{"issues", "develop", "1", "--name", "x\a"}, `name: "x\u0007"`, ""},
		{"number keeps its digits", "", set("--field", "Story Points", "--value", "0.12345678"), `{number: 0.12345678}`, ""},
		{"zero points", "", set("--points", "0"), `{number: 0}`, ""},
		{"a title that looks like an empty list", "", []string{"issues", "edit", "1", "--title", "[]"}, `"title":"[]"`, ""},
		{"one multi-select option", multi, set("--field", "Areas", "--value", "app"), `{multiSelectOptionIds: ["o_2"]}`, ""},
		{"many multi-select options", multi, set("--field", "Areas", "--value", "Web, App"), `{multiSelectOptionIds: ["o_1", "o_2"]}`, ""},
		{"multi-select option with a comma", multi, set("--field", "Areas", "--value", "Sea, air"), `{multiSelectOptionIds: ["o_3"]}`, ""},
		{"clear a multi-select", multi, []string{"items", "clear", "1", "--project-number", "3", "--field", "Areas"}, `fieldId: "f_m"`, ""},
		{"iteration of the named field", twoSprints, set("--field", "Cycle", "--value", "One"), `fieldId: "f_b"`, "f_a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var respond func(http.ResponseWriter, string) bool
			if tc.fields != "" {
				respond = fieldsResponse(tc.fields)
			}
			writes := recordWrites(t, respond)
			if _, stderr, err := runGxBoth(t, tc.args...); err != nil {
				t.Fatalf("%v\n%s", err, stderr)
			}
			if len(*writes) == 0 {
				t.Fatal("no write was sent")
			}
			got := (*writes)[0]
			if !strings.Contains(got, tc.want) || (tc.wantNot != "" && strings.Contains(got, tc.wantNot)) {
				t.Errorf("sent %s\nwant %s, without %q", got, tc.want, tc.wantNot)
			}
		})
	}
}

// Flags that could only be ignored, or that the API would refuse, stop the
// command with exit 3 before any write.
func TestRefusedBeforeAnyWrite(t *testing.T) {
	for _, args := range [][]string{
		{"sub-issues", "reorder", "1", "2"},
		{"sub-issues", "reorder", "1", "2", "--after", "3", "--before", "4"},
		{"sub-issues", "add", "1", "2", "--label", "x"},
		{"sub-issues", "add", "1", "2", "--title", "x"},
		{"issues", "close", "1", "--reason", "wontfix"},
		{"bulk", "close", "--label", "a", "--reason", "wontfix", "--yes"},
		{"issues", "create", "--title", "t", "--status", "Backlog"},
		{"issues", "create", "--title", "t", "--points", "0"},
		{"issues", "create", "--title", "t", "--project-number", "3", "--field", "Component"},
		{"issues", "create", "--title", "t", "--type", ""},
		{"issues", "create", "--title", "t", "--milestone", ""},
		{"issues", "create", "--title", "t", "--label", ""},
		{"issues", "create", "--title", "t", "--assignee", ""},
		{"issues", "create", "--title", "t", "--project-number", "3", "--status", ""},
		{"issues", "create", "--title", "t", "--project-number", "3", "--priority", ""},
		{"issues", "create", "--title", "t", "--project-number", "3", "--iteration", ""},
		{"issues", "create", "--title", "t", "--project-number", "3", "--points", "NaN"},
		{"issues", "create", "--title", "t", "--project-number", "3", "--points", "Inf"},
		{"bulk", "edit", "--label", "a", "--add-label", "x", "--set-milestone", "", "--yes"},
		{"bulk", "edit", "--label", "a", "--add-label", "", "--set-milestone", "v2.1", "--yes"},
		{"bulk", "edit", "--label", "a", "--add-label", "x", "--remove-label", "", "--yes"},
		{"issues", "edit", "1"},
		{"issues", "edit", "1", "--body", ""},
		{"issues", "edit", "1", "--title", ""},
		{"issues", "edit", "1", "--assignee", ""},
		{"issues", "edit", "1", "--add-label", "x", "--type", ""},
		{"issues", "edit", "1", "--milestone", "v2.1", "--remove-milestone"},
		{"milestones", "edit", "1"},
		{"milestones", "edit", "1", "--title", "t", "--description", ""},
		{"items", "set", "1", "--project-number", "3", "--points", "1", "--status", ""},
		{"items", "convert-draft", "PVTI_1", "--project-number", "4"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			writes := recordWrites(t, nil)
			_, err := runGx(t, baseArgs(args...)...)
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 {
				t.Errorf("err = %v, want a validation error (exit 3)", err)
			}
			if len(*writes) != 0 {
				t.Errorf("sent %v", *writes)
			}
		})
	}
}

func TestNumberFieldRefusesNaN(t *testing.T) {
	writes := recordWrites(t, nil)
	if _, err := runGx(t, baseArgs("items", "set", "1", "--project-number", "3", "--field", "Story Points", "--value", "NaN")...); err == nil {
		t.Error("NaN was accepted")
	}
	if len(*writes) != 0 {
		t.Errorf("sent %v", *writes)
	}
}

// GitHub answers without a linked branch when it created none.
func TestDevelopFailsWithoutALinkedBranch(t *testing.T) {
	recordWrites(t, func(w http.ResponseWriter, document string) bool {
		if !strings.Contains(document, "createLinkedBranch") {
			return false
		}
		io.WriteString(w, `{"data":{"createLinkedBranch":{"linkedBranch":null}}}`)
		return true
	})
	if _, err := runGx(t, baseArgs("issues", "develop", "1", "--name", "taken")...); err == nil {
		t.Error("reported a branch that GitHub did not create")
	}
}

func TestCreateSetsZeroPoints(t *testing.T) {
	writes := recordWrites(t, nil)
	if _, err := runGx(t, baseArgs("issues", "create", "--title", "t", "--project-number", "3", "--points", "0")...); err != nil {
		t.Fatal(err)
	}
	if last := (*writes)[len(*writes)-1]; !strings.Contains(last, "{number: 0}") {
		t.Errorf("last write = %s", last)
	}
}

func TestItemsGetShowsMultiSelect(t *testing.T) {
	recordWrites(t, func(w http.ResponseWriter, document string) bool {
		if !strings.Contains(document, "ProjectV2ItemFieldMultiSelectValue") {
			return false
		}
		io.WriteString(w, `{"data":{"node":{"projectItems":{"nodes":[{"project":{"number":3},"fieldValues":{"nodes":[{"field":{"name":"Areas"},"value":"Web, App"}]}}]}}}}`)
		return true
	})
	out, err := runGx(t, baseArgs("items", "get", "1", "--project-number", "3")...)
	if err != nil || !strings.Contains(out, "Web, App") {
		t.Errorf("out = %q, err = %v", out, err)
	}
}
