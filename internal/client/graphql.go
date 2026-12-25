package client

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// graphqlURL is a var (not const) so tests can point it at an httptest server.
var graphqlURL = "https://api.github.com/graphql"

// GraphQL executes a GraphQL query/mutation and returns the data field.
func (c *Client) GraphQL(ctx context.Context, query string, variables map[string]any) (json.RawMessage, error) {
	body := map[string]any{"query": query}
	if variables != nil {
		body["variables"] = variables
	}

	if c.verbose {
		fmt.Fprintf(os.Stderr, "→ GraphQL (%d chars)\n", len(query))
	}

	// Queries are reads sent as POST: retried like GETs and allowed under
	// --dry-run. Mutations are writes and are neither retried nor sent in dry-run.
	mutation := isMutation(query)
	resp, err := c.send(ctx, "POST", graphqlURL, body, !mutation, mutation)
	if err != nil {
		return nil, err
	}

	// GraphQL wraps everything in {data: ..., errors: [...]}
	var result struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Type       string `json:"type"`
			Path       []any  `json:"path"` // field names and list indexes
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(resp, &result); err != nil {
		// A non-JSON 200 body (e.g. an HTML proxy/rate-limit page) is a failure,
		// not data — surface it instead of handing raw bytes downstream.
		return nil, fmt.Errorf("graphql: unexpected non-JSON response: %s", truncate(string(resp), 200))
	}
	if len(result.Errors) > 0 {
		msg := result.Errors[0].Message
		if p := result.Errors[0].Path; len(p) > 0 {
			parts := make([]string, len(p))
			for i, element := range p {
				parts[i] = fmt.Sprint(element)
			}
			msg = fmt.Sprintf("%s (at %s)", msg, strings.Join(parts, "."))
		}
		kind := result.Errors[0].Type
		if kind == "" {
			kind = result.Errors[0].Extensions.Code
		}
		return nil, &APIError{StatusCode: 200, Message: msg, GraphQLType: kind}
	}
	if len(result.Data) == 0 || string(result.Data) == "null" {
		return nil, fmt.Errorf("graphql: empty data with no errors (response: %s)", truncate(string(resp), 200))
	}
	return result.Data, nil
}

// String renders s as a GraphQL string literal. JSON's escapes are a subset of
// GraphQL's; Go's %q is not, it writes \a, \v, \x00 and \U000e0067, which GraphQL
// rejects. Use it for text that people write; ids can stay with %q.
func String(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

// isMutation reports whether a GraphQL document's operation is a mutation,
// ignoring leading whitespace and # comments.
func isMutation(doc string) bool {
	for _, line := range strings.Split(doc, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return strings.HasPrefix(line, "mutation")
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// IssueNodeID resolves an issue number to its GraphQL node ID.
func (c *Client) IssueNodeID(ctx context.Context, number int) (string, error) {
	query := fmt.Sprintf(`{
		repository(owner: %q, name: %q) {
			issue(number: %d) { id }
		}
	}`, c.owner, c.repo, number)

	data, err := c.GraphQL(ctx, query, nil)
	if err != nil {
		return "", err
	}

	var resp struct {
		Repository struct {
			Issue struct {
				ID string `json:"id"`
			} `json:"issue"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return "", err
	}
	if resp.Repository.Issue.ID == "" {
		return "", fmt.Errorf("issue #%d not found", number)
	}
	return resp.Repository.Issue.ID, nil
}

// ProjectNodeID resolves a project number to its GraphQL node ID.
func (c *Client) ProjectNodeID(ctx context.Context, projectNumber int) (string, error) {
	query := fmt.Sprintf(`{
		organization(login: %q) {
			projectV2(number: %d) { id }
		}
	}`, c.owner, projectNumber)

	data, err := c.GraphQL(ctx, query, nil)
	if err != nil {
		return "", err
	}

	var resp struct {
		Organization struct {
			ProjectV2 struct {
				ID string `json:"id"`
			} `json:"projectV2"`
		} `json:"organization"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return "", err
	}
	if resp.Organization.ProjectV2.ID == "" {
		return "", fmt.Errorf("project #%d not found", projectNumber)
	}
	return resp.Organization.ProjectV2.ID, nil
}
