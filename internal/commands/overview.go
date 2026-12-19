package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sync"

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
	Long: `Parallel fetch of a few repo-level numbers (REST, current repo only):
  open_issues_sample  size of the first page of open issues (at most 1, NOT a total)
  must_do_count       open issues labelled "must-do" (0 if the label does not exist; max 100)
  open_bugs           open issues labelled "type:bug" (0 if the label does not exist; max 100)
  milestones          up to 10 open milestones with progress ([] when none)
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

		// Open issues count
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := c.Get(context.Background(), "issues", url.Values{"state": {"open"}, "per_page": {"1"}})
			if err != nil {
				mu.Lock()
				result["open_issues_error"] = err.Error()
				mu.Unlock()
				return
			}
			var issues []json.RawMessage
			_ = json.Unmarshal(data, &issues)
			mu.Lock()
			result["open_issues_sample"] = len(issues)
			mu.Unlock()
		}()

		// Must-do count
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := c.Get(context.Background(), "issues", url.Values{"state": {"open"}, "labels": {"must-do"}, "per_page": {"100"}})
			if err != nil {
				mu.Lock()
				result["must_do_error"] = err.Error()
				mu.Unlock()
				return
			}
			var issues []json.RawMessage
			_ = json.Unmarshal(data, &issues)
			mu.Lock()
			result["must_do_count"] = len(issues)
			mu.Unlock()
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
			data, err := c.Get(context.Background(), "issues", url.Values{"state": {"open"}, "labels": {"type:bug"}, "per_page": {"100"}})
			if err != nil {
				mu.Lock()
				result["open_bugs_error"] = err.Error()
				mu.Unlock()
				return
			}
			var issues []json.RawMessage
			_ = json.Unmarshal(data, &issues)
			mu.Lock()
			result["open_bugs"] = len(issues)
			mu.Unlock()
		}()

		wg.Wait()

		out, _ := json.Marshal(result)
		return printData("", out)
	},
}
