package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/nicolasacchi/gx/internal/client"
	"github.com/spf13/cobra"
)

var (
	bulkLabel        []string
	bulkMilestone    string
	bulkAddLabels    []string
	bulkRemLabels    []string
	bulkSetMilestone string
	bulkReason       string
)

func init() {
	rootCmd.AddCommand(bulkCmd)
	bulkCmd.AddCommand(bulkEditCmd)
	bulkCmd.AddCommand(bulkCloseCmd)

	bulkEditCmd.Flags().StringSliceVar(&bulkLabel, "label", nil, "Filter by labels")
	bulkEditCmd.Flags().StringVar(&bulkMilestone, "milestone", "", "Filter by milestone")
	bulkEditCmd.Flags().StringSliceVar(&bulkAddLabels, "add-label", nil, "Label(s) to add to all matching issues")
	bulkEditCmd.Flags().StringSliceVar(&bulkRemLabels, "remove-label", nil, "Label(s) to remove from all matching issues")
	bulkEditCmd.Flags().StringVar(&bulkSetMilestone, "set-milestone", "", "Set milestone (by title) on all matching issues")

	bulkCloseCmd.Flags().StringSliceVar(&bulkLabel, "label", nil, "Filter by labels")
	bulkCloseCmd.Flags().StringVar(&bulkMilestone, "milestone", "", "Filter by milestone")
	bulkCloseCmd.Flags().StringVar(&bulkReason, "reason", "", "Close reason: completed, not_planned, duplicate")
}

var bulkCmd = &cobra.Command{
	Use:   "bulk",
	Short: "Batch operations on multiple issues",
}

var bulkEditCmd = &cobra.Command{
	Use:   "edit",
	Short: "Bulk edit issues matching filters",
	Long: `Add/remove labels or set a milestone on all issues matching a filter.

Examples:
  gx bulk edit --label "type:bug" --add-label "must-do"
  gx bulk edit --milestone "v2.1" --add-label "ready" --remove-label "stale"
  gx bulk edit --label "needs:spec" --set-milestone "Triage"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		if err := refuseEmptyFlags(cmd, "add-label", "remove-label", "set-milestone"); err != nil {
			return err
		}
		if len(bulkAddLabels) == 0 && len(bulkRemLabels) == 0 && bulkSetMilestone == "" {
			return fmt.Errorf("specify at least one of --add-label, --remove-label, --set-milestone")
		}
		// Refuse an unscoped bulk edit: an empty filter resolves to the first 100
		// open issues, so a stray invocation would rewrite live tickets en masse.
		// Normalize first so a degenerate selector (--label " " or --label ",",
		// which parse to a non-empty slice of blanks) can't slip past len().
		bulkLabel = nonBlankLabels(bulkLabel)
		bulkMilestone = strings.TrimSpace(bulkMilestone)
		if len(bulkLabel) == 0 && bulkMilestone == "" {
			return fmt.Errorf("bulk edit requires at least one selector: --label or --milestone")
		}

		var milestoneNum int
		if bulkSetMilestone != "" {
			milestoneNum, err = resolveMilestoneNumber(c, bulkSetMilestone)
			if err != nil {
				return err
			}
		}

		issues, err := fetchFilteredIssues(c)
		if err != nil {
			return err
		}

		fmt.Fprintf(os.Stderr, "bulk edit: %d issues match (labels=%v milestone=%q)\n", len(issues), bulkLabel, bulkMilestone)
		if dryRun() {
			fmt.Fprintf(os.Stderr, "--dry-run: would edit %d issues, no changes made\n", len(issues))
			return nil
		}
		if err := requireConfirm(fmt.Sprintf("editing %d issues", len(issues))); err != nil {
			return err
		}
		var success, fail int
		var lastErr error
		for _, num := range issues {
			ok := true
			for _, l := range bulkAddLabels {
				if _, e := c.Post(context.Background(), fmt.Sprintf("issues/%d/labels", num), map[string]any{"labels": []string{l}}); e != nil {
					fmt.Fprintf(os.Stderr, "  failed: #%d add %q — %s\n", num, l, e)
					ok, lastErr = false, e
				}
			}
			for _, l := range bulkRemLabels {
				if e := c.Delete(context.Background(), fmt.Sprintf("issues/%d/labels/%s", num, url.PathEscape(l))); e != nil && !labelAlreadyAbsent(e) {
					fmt.Fprintf(os.Stderr, "  failed: #%d remove %q — %s\n", num, l, e)
					ok, lastErr = false, e
				}
			}
			if bulkSetMilestone != "" {
				if _, e := c.Patch(context.Background(), fmt.Sprintf("issues/%d", num), map[string]any{"milestone": milestoneNum}); e != nil {
					fmt.Fprintf(os.Stderr, "  failed: #%d set-milestone — %s\n", num, e)
					ok, lastErr = false, e
				}
			}
			if ok {
				success++
			} else {
				fail++
			}
		}
		fmt.Fprintf(os.Stderr, "done: %d updated, %d failed\n", success, fail)
		return bulkError(fail, len(issues), lastErr)
	},
}

var bulkCloseCmd = &cobra.Command{
	Use:   "close",
	Short: "Bulk close issues matching filters",
	Long: `Close all issues matching a filter.

Examples:
  gx bulk close --label "needs:spec" --reason "not_planned"
  gx bulk close --milestone "old-milestone"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		reason, err := closeReason(bulkReason)
		if err != nil {
			return err
		}
		// Refuse an unscoped bulk close: with no filter, fetchFilteredIssues
		// resolves to the first 100 open issues, so a stray `gx bulk close`
		// would silently close up to 100 live tickets.
		// Normalize first so a degenerate selector (--label " " or --label ",",
		// which parse to a non-empty slice of blanks) can't slip past len().
		bulkLabel = nonBlankLabels(bulkLabel)
		bulkMilestone = strings.TrimSpace(bulkMilestone)
		if len(bulkLabel) == 0 && bulkMilestone == "" {
			return fmt.Errorf("bulk close requires at least one selector: --label or --milestone")
		}

		issues, err := fetchFilteredIssues(c)
		if err != nil {
			return err
		}

		fmt.Fprintf(os.Stderr, "bulk close: %d issues match (labels=%v milestone=%q)\n", len(issues), bulkLabel, bulkMilestone)
		if dryRun() {
			fmt.Fprintf(os.Stderr, "--dry-run: would close %d issues, no changes made\n", len(issues))
			return nil
		}
		if err := requireConfirm(fmt.Sprintf("closing %d issues", len(issues))); err != nil {
			return err
		}
		body := map[string]any{"state": "closed"}
		if reason != "" {
			body["state_reason"] = reason
		}

		var success, fail int
		var lastErr error
		for _, num := range issues {
			_, err := c.Patch(context.Background(), fmt.Sprintf("issues/%d", num), body)
			if err != nil {
				fmt.Fprintf(os.Stderr, "  failed: #%d — %s\n", num, err)
				fail++
				lastErr = err
			} else {
				success++
			}
		}
		fmt.Fprintf(os.Stderr, "done: %d closed, %d failed\n", success, fail)
		return bulkError(fail, len(issues), lastErr)
	},
}

// bulkError is the result of a bulk write: nil when every issue succeeded. It
// wraps the last error, which decides the exit code (403 → 2, 429 → 5, ...).
func bulkError(fail, total int, lastErr error) error {
	if fail == 0 {
		return nil
	}
	return fmt.Errorf("%d of %d issues failed: %w", fail, total, lastErr)
}

// labelAlreadyAbsent recognises GitHub's answer when the label to remove is not
// on the issue: there is nothing to do, so it is not a failure.
func labelAlreadyAbsent(err error) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == 404 && strings.Contains(apiErr.Message, "Label does not exist")
}

// nonBlankLabels trims each --label value and drops blank/whitespace-only
// entries, so a degenerate selector can neither satisfy the selector guard nor
// reach fetchFilteredIssues as an empty `labels=` element.
func nonBlankLabels(in []string) []string {
	out := make([]string, 0, len(in))
	for _, l := range in {
		if s := strings.TrimSpace(l); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func fetchFilteredIssues(c *client.Client) ([]int, error) {
	params := url.Values{
		"state": {"open"},
	}
	if len(bulkLabel) > 0 {
		params.Set("labels", strings.Join(bulkLabel, ","))
	}
	if bulkMilestone != "" {
		// Resolve milestone title to number
		num, err := resolveMilestoneNumber(c, bulkMilestone)
		if err != nil {
			return nil, err
		}
		params.Set("milestone", fmt.Sprintf("%d", num))
	}

	// Pull requests are excluded and all pages are walked, so a bulk operation
	// never touches PRs nor silently stops at the first 100 matches.
	data, _, err := listRealIssues(c, params, 0)
	if err != nil {
		return nil, err
	}

	var issues []struct {
		Number int `json:"number"`
	}
	if err := json.Unmarshal(data, &issues); err != nil {
		return nil, fmt.Errorf("parse issues: %w", err)
	}

	nums := make([]int, len(issues))
	for i, issue := range issues {
		nums[i] = issue.Number
	}
	return nums, nil
}
