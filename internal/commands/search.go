package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// maxSearchResults is GitHub's own limit on the results of one search.
const maxSearchResults = 1000

var (
	searchLabel     []string
	searchState     string
	searchMilestone string
)

func init() {
	rootCmd.AddCommand(searchCmd)

	listVar(searchCmd, &searchLabel, "label", "Filter by labels")
	searchCmd.Flags().StringVar(&searchState, "state", "", "Filter by state: open, closed")
	searchCmd.Flags().StringVar(&searchMilestone, "milestone", "", "Filter by milestone")
	searchCmd.Flags().BoolVar(&fullFlag, "full", false, "Include the issue bodies in the JSON rows")
}

var searchCmd = &cobra.Command{
	Use:   "search [query]",
	Short: "Search issues",
	Long: `Search issues by text query and/or filters.

--limit 0 shows all results, up to the 1,000 that GitHub's search returns.

Examples:
  gx search "login error"
  gx search --label "type:bug" --state open
  gx search --milestone "v2.1"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}

		if err := refuseEmptyFlags(cmd, "label"); err != nil {
			return err
		}

		// Build GitHub search query
		q := fmt.Sprintf("repo:%s/%s is:issue", c.Owner(), c.Repo())
		if len(args) > 0 {
			q += " " + strings.Join(args, " ")
		}
		if searchState != "" {
			q += " state:" + searchState
		}
		for _, l := range searchLabel {
			q += fmt.Sprintf(` label:"%s"`, l)
		}
		if searchMilestone != "" {
			q += fmt.Sprintf(` milestone:"%s"`, searchMilestone)
		}

		// Use the search API (not repo issues API — supports full text)
		params := url.Values{
			"q":     {q},
			"sort":  {"updated"},
			"order": {"desc"},
		}

		limit := limitFlag
		if limit <= 0 || limit > maxSearchResults {
			limit = maxSearchResults
		}
		perPage := min(limit, 100)
		params.Set("per_page", strconv.Itoa(perPage))

		var items []json.RawMessage
		total := 0
		for page := 1; ; page++ {
			params.Set("page", strconv.Itoa(page))
			data, err := c.GetRoot(context.Background(), "search/issues", params)
			if err != nil {
				return err
			}
			var resp struct {
				TotalCount int               `json:"total_count"`
				Items      []json.RawMessage `json:"items"`
			}
			if err := json.Unmarshal(data, &resp); err != nil {
				return fmt.Errorf("unexpected search response: %w", err)
			}
			total = resp.TotalCount
			items = append(items, resp.Items...)
			if len(items) >= limit || len(items) >= total || len(resp.Items) < perPage {
				break
			}
		}
		if len(items) > limit {
			items = items[:limit]
		}

		fmt.Fprintf(os.Stderr, "search: %d total results\n", total)
		if limitFlag <= 0 && total > maxSearchResults {
			fmt.Fprintf(os.Stderr, "note: GitHub's search returns at most %d results; narrow the query for the rest\n", maxSearchResults)
		}

		return printData("search", dropBodies(flattenIssues(json.RawMessage(mustMarshal(items)), "")))
	},
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
