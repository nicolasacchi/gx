package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/nicolasacchi/gx/internal/client"
)

// flattenIssue converts a GitHub REST API issue into a flat map.
func flattenIssue(raw json.RawMessage) map[string]any {
	var issue struct {
		Number    int                      `json:"number"`
		Title     string                   `json:"title"`
		State     string                   `json:"state"`
		Body      string                   `json:"body"`
		HTMLURL   string                   `json:"html_url"`
		CreatedAt string                   `json:"created_at"`
		UpdatedAt string                   `json:"updated_at"`
		ClosedAt  string                   `json:"closed_at"`
		User      *struct{ Login string }  `json:"user"`
		Assignee  *struct{ Login string }  `json:"assignee"`
		Assignees []struct{ Login string } `json:"assignees"`
		Labels    []struct{ Name string }  `json:"labels"`
		Milestone *struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
		} `json:"milestone"`
		Type *struct {
			Name string `json:"name"`
		} `json:"type"`
	}
	if json.Unmarshal(raw, &issue) != nil {
		return nil
	}

	flat := map[string]any{
		"number":     issue.Number,
		"title":      issue.Title,
		"state":      issue.State,
		"url":        issue.HTMLURL,
		"created_at": issue.CreatedAt,
		"updated_at": issue.UpdatedAt,
	}
	if issue.Body != "" {
		flat["body"] = issue.Body
	}
	if issue.ClosedAt != "" {
		flat["closed_at"] = issue.ClosedAt
	}
	if issue.User != nil {
		flat["user"] = issue.User.Login
	}
	if issue.Assignee != nil {
		flat["assignee"] = issue.Assignee.Login
	}
	if len(issue.Assignees) > 0 {
		names := make([]string, len(issue.Assignees))
		for i, a := range issue.Assignees {
			names[i] = a.Login
		}
		flat["assignees"] = names
	}
	if len(issue.Labels) > 0 {
		names := make([]string, len(issue.Labels))
		for i, l := range issue.Labels {
			names[i] = l.Name
		}
		flat["labels"] = names
	}
	if issue.Milestone != nil {
		flat["milestone"] = issue.Milestone.Title
		flat["milestone_number"] = issue.Milestone.Number
	}
	if issue.Type != nil {
		flat["type"] = issue.Type.Name
	}
	return flat
}

// flattenIssues flattens an array of GitHub issues. note is the end of the
// "issues: 50 results" line, see moreNote.
func flattenIssues(data json.RawMessage, note string) json.RawMessage {
	var issues []json.RawMessage
	if json.Unmarshal(data, &issues) != nil {
		return data
	}

	issues = dropPullRequests(issues)
	fmt.Fprintf(os.Stderr, "issues: %d results%s\n", len(issues), note)

	var flattened []map[string]any
	for _, raw := range issues {
		if flat := flattenIssue(raw); flat != nil {
			flattened = append(flattened, flat)
		}
	}
	if flattened == nil {
		flattened = []map[string]any{}
	}
	out, _ := json.Marshal(flattened)
	return out
}

// parseNumber parses a string as an int (for issue/milestone numbers).
func parseNumber(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid number: %s", s)
	}
	return n, nil
}

// isPullRequest reports whether a REST /issues element is really a pull request
// (the issues endpoint returns PRs too; they carry a "pull_request" key).
func isPullRequest(raw json.RawMessage) bool {
	var probe struct {
		PullRequest json.RawMessage `json:"pull_request"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return false
	}
	return len(probe.PullRequest) > 0 && string(probe.PullRequest) != "null"
}

// dropPullRequests removes pull requests from a list of REST issue objects.
func dropPullRequests(items []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(items))
	for _, it := range items {
		if !isPullRequest(it) {
			out = append(out, it)
		}
	}
	return out
}

// listRealIssues pages through the REST issues endpoint, discarding pull
// requests, until limit real issues are collected (limit <= 0 means all) or
// the results run out. It looks for one issue over the limit, so that more
// tells whether others exist. params must not contain page/per_page.
func listRealIssues(c *client.Client, params url.Values, limit int) (issues json.RawMessage, more bool, err error) {
	perPage := 100
	if limit > 0 && limit < perPage {
		perPage = limit + 1
	}
	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}
	q.Set("per_page", strconv.Itoa(perPage))
	collected := []json.RawMessage{}
	for q != nil {
		data, next, err := c.GetPage(context.Background(), "issues", q)
		if err != nil {
			return nil, false, err
		}
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, false, fmt.Errorf("unexpected issues response: %w", err)
		}
		collected = append(collected, dropPullRequests(items)...)
		if limit > 0 && len(collected) > limit {
			collected, more = collected[:limit], true
			break
		}
		q = next
	}
	issues, err = json.Marshal(collected)
	return issues, more, err
}

// listPages pages through a repo-scoped REST list until limit rows are
// collected (limit <= 0 means all) or a page comes back short. It asks for one
// row over the limit, so that more tells whether others exist. params must not
// contain page/per_page.
func listPages(c *client.Client, path string, params url.Values, limit int) (rows []json.RawMessage, more bool, err error) {
	perPage := 100
	if limit > 0 && limit < perPage {
		perPage = limit + 1
	}
	for page := 1; ; page++ {
		q := url.Values{"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
		for k, v := range params {
			q[k] = v
		}
		data, err := c.Get(context.Background(), path, q)
		if err != nil {
			return nil, false, err
		}
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, false, fmt.Errorf("unexpected %s response: %w", path, err)
		}
		rows = append(rows, items...)
		if limit > 0 && len(rows) > limit {
			return rows[:limit], true, nil
		}
		if len(items) < perPage {
			return rows, false, nil
		}
	}
}

// moreNote is the end of a "labels: 50" line when --limit stopped the list.
func moreNote(more bool, limit int) string {
	if !more {
		return ""
	}
	return fmt.Sprintf(" (stopped at --limit %d, there are more; --limit 0 = all)", limit)
}

// pageInfo is the cursor of a GraphQL connection.
type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

// afterArg renders the "after" argument of a GraphQL connection.
func afterArg(cursor string) string {
	if cursor == "" {
		return ""
	}
	return fmt.Sprintf(", after: %q", cursor)
}

// dropBodies leaves the issue bodies out of a list (they are most of its size)
// and says so on stderr. The bodies stay with --full, or when --jq asks for them.
func dropBodies(rows json.RawMessage) json.RawMessage {
	if fullFlag || strings.Contains(jqFlag, "body") || !isJSONMode() {
		return rows
	}
	var issues []map[string]any
	if json.Unmarshal(rows, &issues) != nil {
		return rows
	}
	dropped := false
	for _, issue := range issues {
		if _, ok := issue["body"]; ok {
			delete(issue, "body")
			dropped = true
		}
	}
	if !dropped {
		return rows
	}
	if !quietFlag {
		fmt.Fprintln(os.Stderr, "note: field left out: body; --full adds it ('gx issues get <number>' for one issue)")
	}
	out, _ := json.Marshal(issues)
	return out
}
