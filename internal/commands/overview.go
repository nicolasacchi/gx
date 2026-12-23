package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/nicolasacchi/gx/internal/client"
	"github.com/spf13/cobra"
)

var overviewProjectNum int

func init() {
	rootCmd.AddCommand(overviewCmd)
	overviewCmd.Flags().IntVar(&overviewProjectNum, "project-number", 0, "Project number (optional)")
}

var overviewCmd = &cobra.Command{
	Use:   "overview",
	Short: "Project health snapshot (parallel fetch)",
	Long: `Parallel fetch of a few repo-level numbers (current repo only):
  open_issues    open issues, pull requests excluded
  must_do_count  open issues labelled "must-do"
  open_bugs      open issues of the native type "Bug" (see 'gx issues types')
  milestones     up to 10 open milestones with progress ([] when none)
When the label or the type does not exist the number is null, not 0, and
must_do_reason or open_bugs_reason says so.
A failed sub-request is reported as <name>_error instead of being dropped.
It does not read the project board (no blocked items, no board status).

Examples:
  gx overview
  gx overview --project-number 1`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}

		result := map[string]any{"owner": c.Owner(), "repo": c.Repo()}
		var mu sync.Mutex
		var wg sync.WaitGroup

		// Open issues and must-do count
		wg.Add(1)
		go func() {
			defer wg.Done()
			open, mustDo, err := countOpenIssues(c)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				result["open_issues_error"] = err.Error()
				result["must_do_error"] = err.Error()
				return
			}
			result["open_issues"] = open
			result["must_do_count"] = mustDo
			if mustDo == nil {
				result["must_do_reason"] = `the repository has no label "must-do"`
			}
		}()

		// Milestones
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := c.Get(context.Background(), "milestones", url.Values{"state": {"open"}, "per_page": {"10"}})
			if err != nil {
				mu.Lock()
				result["milestones_error"] = err.Error()
				mu.Unlock()
				return
			}
			var milestones []struct {
				Title        string `json:"title"`
				OpenIssues   int    `json:"open_issues"`
				ClosedIssues int    `json:"closed_issues"`
				DueOn        string `json:"due_on"`
			}
			_ = json.Unmarshal(data, &milestones)
			ms := []map[string]any{}
			for _, m := range milestones {
				total := m.OpenIssues + m.ClosedIssues
				pct := 0
				if total > 0 {
					pct = m.ClosedIssues * 100 / total
				}
				ms = append(ms, map[string]any{
					"title":    m.Title,
					"progress": fmt.Sprintf("%d%% (%d/%d)", pct, m.ClosedIssues, total),
					"due":      m.DueOn,
				})
			}
			mu.Lock()
			result["milestones"] = ms
			mu.Unlock()
		}()

		// Bug count
		wg.Add(1)
		go func() {
			defer wg.Done()
			bugs, err := countOpenBugs(c)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				result["open_bugs_error"] = err.Error()
				return
			}
			result["open_bugs"] = bugs
			if bugs == nil {
				result["open_bugs_reason"] = `the repository has no issue type "Bug"`
			}
		}()

		wg.Wait()

		out, _ := json.Marshal(result)
		return printData("", out)
	},
}

// countOpenIssues returns the open issues of the repository and those labelled
// "must-do", nil when the label does not exist. GraphQL counts issues without
// pull requests and without reading them.
func countOpenIssues(c *client.Client) (open int, mustDo *int, err error) {
	data, err := c.GraphQL(context.Background(), `query($owner: String!, $repo: String!) {
  repository(owner: $owner, name: $repo) {
    issues(states: OPEN) { totalCount }
    label(name: "must-do") { issues(states: OPEN) { totalCount } }
  }
}`, map[string]any{"owner": c.Owner(), "repo": c.Repo()})
	if err != nil {
		return 0, nil, err
	}
	type count struct {
		TotalCount int `json:"totalCount"`
	}
	var resp struct {
		Repository *struct {
			Issues count `json:"issues"`
			Label  *struct {
				Issues count `json:"issues"`
			} `json:"label"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return 0, nil, fmt.Errorf("unexpected issue counts: %w", err)
	}
	if resp.Repository == nil {
		return 0, nil, fmt.Errorf("repository %s/%s not found", c.Owner(), c.Repo())
	}
	if l := resp.Repository.Label; l != nil {
		mustDo = &l.Issues.TotalCount
	}
	return resp.Repository.Issues.TotalCount, mustDo, nil
}

// countOpenBugs counts the open issues of the native type "Bug" over all
// pages, nil when the repository has no such type: GitHub answers 422 for it.
func countOpenBugs(c *client.Client) (*int, error) {
	const perPage = 100
	n := 0
	for page := 1; ; page++ {
		data, err := c.Get(context.Background(), "issues", url.Values{
			"state": {"open"}, "type": {"Bug"}, "per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)},
		})
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity {
			for _, v := range apiErr.Errors {
				if v.Field == "type" && v.Code == "invalid" {
					return nil, nil
				}
			}
		}
		if err != nil {
			return nil, err
		}
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, fmt.Errorf("unexpected issues response: %w", err)
		}
		n += len(dropPullRequests(items))
		if len(items) < perPage {
			return &n, nil
		}
	}
}
