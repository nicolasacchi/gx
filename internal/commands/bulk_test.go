package commands

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nicolasacchi/gx/internal/client"
)

// bulkServer lists issues 11 and 12 and answers each write with the status that
// status returns for it.
func bulkServer(t *testing.T, message string, status func(r *http.Request) int) {
	t.Helper()
	serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			restHandler(w, r)
			return
		}
		w.WriteHeader(status(r))
		_, _ = io.WriteString(w, `{"message":"`+message+`"}`)
	})
}

func TestBulkFailuresSetTheExitCode(t *testing.T) {
	verbs := map[string][]string{
		"close":         {"bulk", "close", "--label", "x", "--yes"},
		"add label":     {"bulk", "edit", "--label", "x", "--add-label", "y", "--yes"},
		"remove label":  {"bulk", "edit", "--label", "x", "--remove-label", "y", "--yes"},
		"set milestone": {"bulk", "edit", "--label", "x", "--set-milestone", "v2.1", "--yes"},
	}
	for name, args := range verbs {
		t.Run(name, func(t *testing.T) {
			// every write fails
			bulkServer(t, "Forbidden", func(*http.Request) int { return http.StatusForbidden })
			_, stderr, err := runGxBoth(t, args...)
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || apiErr.ExitCode() != 2 || !strings.Contains(err.Error(), "2 of 2") {
				t.Errorf("total failure: got %v", err)
			}
			if !strings.Contains(stderr, ", 2 failed") {
				t.Errorf("counts missing: %s", stderr)
			}

			// one of two fails
			bulkServer(t, "Validation Failed", func(r *http.Request) int {
				if strings.Contains(r.URL.Path, "/issues/11") {
					return http.StatusUnprocessableEntity
				}
				return http.StatusOK
			})
			_, _, err = runGxBoth(t, args...)
			if !errors.As(err, &apiErr) || apiErr.ExitCode() != 3 || !strings.Contains(err.Error(), "1 of 2") {
				t.Errorf("partial failure: got %v", err)
			}

			// none fails
			bulkServer(t, "", func(*http.Request) int { return http.StatusOK })
			if _, _, err = runGxBoth(t, args...); err != nil {
				t.Errorf("success: got %v", err)
			}
		})
	}
}

func TestBulkEditRemovingAnAbsentLabelIsNotAFailure(t *testing.T) {
	bulkServer(t, "Label does not exist", func(*http.Request) int { return http.StatusNotFound })
	_, stderr, err := runGxBoth(t, "bulk", "edit", "--label", "x", "--remove-label", "y", "--yes")
	if err != nil || !strings.Contains(stderr, "2 updated, 0 failed") {
		t.Errorf("err %v, stderr %s", err, stderr)
	}
}
