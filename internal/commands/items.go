package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nicolasacchi/gx/internal/client"
	"github.com/spf13/cobra"
)

var (
	itemsProjectNum   int
	itemsStatus       string
	itemsPriority     string
	itemsPoints       float64
	itemsIteration    string
	itemsFields       []string
	itemsValues       []string
	itemsClearField   string
	itemsAddIfMissing bool
	itemsDraftTitle   string
	itemsDraftBody    string
)

var itemsAddProjectNum int

func init() {
	rootCmd.AddCommand(itemsCmd)
	itemsCmd.AddCommand(itemsAddCmd)
	itemsCmd.AddCommand(itemsAddDraftCmd)
	itemsCmd.AddCommand(itemsConvertDraftCmd)
	itemsCmd.AddCommand(itemsGetCmd)
	itemsCmd.AddCommand(itemsSetCmd)
	itemsCmd.AddCommand(itemsClearCmd)
	itemsCmd.AddCommand(itemsArchiveCmd)

	itemsAddCmd.Flags().IntVar(&itemsAddProjectNum, "project-number", 0, "Project number (required)")
	_ = itemsAddCmd.MarkFlagRequired("project-number")

	itemsAddDraftCmd.Flags().IntVar(&itemsProjectNum, "project-number", 0, "Project number (required)")
	itemsAddDraftCmd.Flags().StringVar(&itemsDraftTitle, "title", "", "Draft title (required)")
	itemsAddDraftCmd.Flags().StringVar(&itemsDraftBody, "body", "", "Draft body")
	_ = itemsAddDraftCmd.MarkFlagRequired("project-number")
	_ = itemsAddDraftCmd.MarkFlagRequired("title")

	itemsConvertDraftCmd.Flags().IntVar(&itemsProjectNum, "project-number", 0, "Project number (required)")
	_ = itemsConvertDraftCmd.MarkFlagRequired("project-number")

	itemsGetCmd.Flags().IntVar(&itemsProjectNum, "project-number", 0, "Project number (required)")
	_ = itemsGetCmd.MarkFlagRequired("project-number")

	itemsSetCmd.Flags().IntVar(&itemsProjectNum, "project-number", 0, "Project number (required)")
	itemsSetCmd.Flags().StringVar(&itemsStatus, "status", "", "Set status (e.g., 'In Progress')")
	itemsSetCmd.Flags().StringVar(&itemsPriority, "priority", "", "Set priority (e.g., 'High')")
	itemsSetCmd.Flags().Float64Var(&itemsPoints, "points", 0, "Set story points")
	itemsSetCmd.Flags().StringVar(&itemsIteration, "iteration", "", "Set iteration by title")
	itemsSetCmd.Flags().StringArrayVar(&itemsFields, "field", nil, "Set custom field by name (repeatable; pair with --value)")
	itemsSetCmd.Flags().StringArrayVar(&itemsValues, "value", nil, "Value for the matching --field (repeatable)")
	itemsSetCmd.Flags().BoolVar(&itemsAddIfMissing, "add-if-missing", false, "Add the issue to the project board if it isn't already an item")
	_ = itemsSetCmd.MarkFlagRequired("project-number")

	itemsClearCmd.Flags().IntVar(&itemsProjectNum, "project-number", 0, "Project number (required)")
	itemsClearCmd.Flags().StringVar(&itemsClearField, "field", "", "Field name to clear (required)")
	_ = itemsClearCmd.MarkFlagRequired("project-number")
	_ = itemsClearCmd.MarkFlagRequired("field")

	itemsArchiveCmd.Flags().IntVar(&itemsProjectNum, "project-number", 0, "Project number (required)")
	_ = itemsArchiveCmd.MarkFlagRequired("project-number")
}

var itemsCmd = &cobra.Command{
	Use:   "items",
	Short: "Set project board fields on issues (auto-resolves IDs)",
}

var itemsAddCmd = &cobra.Command{
	Use:   "add <issue-number>",
	Short: "Add an issue to a project board",
	Long: `Add an existing issue to a GitHub Project board.

Examples:
  gx items add 123 --project-number 1`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		issueNum, err := parseNumber(args[0])
		if err != nil {
			return err
		}

		projectID, err := c.ProjectNodeID(context.Background(), itemsAddProjectNum)
		if err != nil {
			return err
		}
		issueID, err := c.IssueNodeID(context.Background(), issueNum)
		if err != nil {
			return err
		}

		query := fmt.Sprintf(`mutation {
			addProjectV2ItemById(input: {projectId: %q, contentId: %q}) {
				item { id }
			}
		}`, projectID, issueID)

		data, err := c.GraphQL(context.Background(), query, nil)
		if err != nil {
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "added #%d to project %d\n", issueNum, itemsAddProjectNum)
		}
		// Only emit the mutation JSON to stdout if the caller explicitly asked for it
		// via --json or --jq. Piped-stdout auto-JSON is not enough — scripts loop over
		// many add calls and don't want every success polluting their log stream.
		if jsonFlag || jqFlag != "" {
			return printData("", data)
		}
		return nil
	},
}

var itemsAddDraftCmd = &cobra.Command{
	Use:   "add-draft",
	Short: "Add a draft issue (board-only item, no backing repo issue) to a project",
	Long: `Create a draft issue directly on a project board. Drafts have a title/body
but no repository issue behind them; convert one later with 'items convert-draft'.

Example:
  gx items add-draft --project-number 3 --title "Spike: evaluate X" --body "notes"`,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		projectID, err := c.ProjectNodeID(context.Background(), itemsProjectNum)
		if err != nil {
			return err
		}
		query := fmt.Sprintf(`mutation {
			addProjectV2DraftIssue(input: {projectId: %q, title: %s, body: %s}) {
				projectItem { id }
			}
		}`, projectID, client.String(itemsDraftTitle), client.String(itemsDraftBody))
		data, err := c.GraphQL(context.Background(), query, nil)
		if err != nil {
			return err
		}
		var resp struct {
			AddProjectV2DraftIssue struct {
				ProjectItem struct {
					ID string `json:"id"`
				} `json:"projectItem"`
			} `json:"addProjectV2DraftIssue"`
		}
		_ = json.Unmarshal(data, &resp)
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "added draft %q to project %d (item %s)\n", itemsDraftTitle, itemsProjectNum, resp.AddProjectV2DraftIssue.ProjectItem.ID)
		}
		out, _ := json.Marshal(map[string]any{"item_id": resp.AddProjectV2DraftIssue.ProjectItem.ID})
		return printData("items.add-draft", out)
	},
}

var itemsConvertDraftCmd = &cobra.Command{
	Use:   "convert-draft <item-id>",
	Short: "Convert a draft item into a real issue in the configured repo",
	Long: `Convert a draft project item (its node id, from 'items add-draft' or the
board) into a real repository issue in --owner/--repo.

Example:
  gx items convert-draft PVTI_xxx --project-number 3`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		// The mutation takes no project, so --project-number is checked here.
		repoQuery := fmt.Sprintf(`{
			repository(owner: %q, name: %q) { id }
			node(id: %s) { ... on ProjectV2Item { project { number } } }
		}`, c.Owner(), c.Repo(), client.String(args[0]))
		repoData, err := c.GraphQL(context.Background(), repoQuery, nil)
		if err != nil {
			return err
		}
		var rr struct {
			Repository struct {
				ID string `json:"id"`
			} `json:"repository"`
			Node struct {
				Project struct {
					Number int `json:"number"`
				} `json:"project"`
			} `json:"node"`
		}
		if json.Unmarshal(repoData, &rr) != nil || rr.Repository.ID == "" {
			return fmt.Errorf("repository %s/%s not found", c.Owner(), c.Repo())
		}
		if n := rr.Node.Project.Number; n != itemsProjectNum {
			if n == 0 {
				return invalidInput("%s is not the id of a project item", args[0])
			}
			return invalidInput("item %s is in project %d, not %d", args[0], n, itemsProjectNum)
		}
		mutation := fmt.Sprintf(`mutation {
			convertProjectV2DraftIssueItemToIssue(input: {itemId: %q, repositoryId: %q}) {
				item { content { ... on Issue { number url } } }
			}
		}`, args[0], rr.Repository.ID)
		data, err := c.GraphQL(context.Background(), mutation, nil)
		if err != nil {
			return err
		}
		var resp struct {
			ConvertProjectV2DraftIssueItemToIssue struct {
				Item struct {
					Content struct {
						Number int    `json:"number"`
						URL    string `json:"url"`
					} `json:"content"`
				} `json:"item"`
			} `json:"convertProjectV2DraftIssueItemToIssue"`
		}
		_ = json.Unmarshal(data, &resp)
		num := resp.ConvertProjectV2DraftIssueItemToIssue.Item.Content.Number
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "converted draft → issue #%d in %s/%s\n", num, c.Owner(), c.Repo())
		}
		out, _ := json.Marshal(map[string]any{"number": num, "url": resp.ConvertProjectV2DraftIssueItemToIssue.Item.Content.URL})
		return printData("items.convert-draft", out)
	},
}

var itemsGetCmd = &cobra.Command{
	Use:   "get <issue-number>",
	Short: "Show an issue's current project field values",
	Long: `Read the current board field values for an issue (the read half of a
read-modify-write loop). Pairs with 'board fields' (which lists definitions).

Example:
  gx items get 123 --project-number 3`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		issueNum, err := parseNumber(args[0])
		if err != nil {
			return err
		}
		issueID, err := c.IssueNodeID(context.Background(), issueNum)
		if err != nil {
			return err
		}
		query := fmt.Sprintf(`{
			node(id: %q) {
				... on Issue {
					projectItems(first: 20) {
						nodes {
							project { number }
							fieldValues(first: 50) {
								nodes {
									... on ProjectV2ItemFieldTextValue { text field { ... on ProjectV2FieldCommon { name } } }
									... on ProjectV2ItemFieldNumberValue { number field { ... on ProjectV2FieldCommon { name } } }
									... on ProjectV2ItemFieldDateValue { date field { ... on ProjectV2FieldCommon { name } } }
									... on ProjectV2ItemFieldSingleSelectValue { name field { ... on ProjectV2FieldCommon { name } } }
									... on ProjectV2ItemFieldMultiSelectValue { value field { ... on ProjectV2FieldCommon { name } } }
									... on ProjectV2ItemFieldIterationValue { title field { ... on ProjectV2FieldCommon { name } } }
								}
							}
						}
					}
				}
			}
		}`, issueID)
		data, err := c.GraphQL(context.Background(), query, nil)
		if err != nil {
			return err
		}
		var resp struct {
			Node struct {
				ProjectItems struct {
					Nodes []struct {
						Project struct {
							Number int `json:"number"`
						} `json:"project"`
						FieldValues struct {
							Nodes []struct {
								Field struct {
									Name string `json:"name"`
								} `json:"field"`
								Text   *string  `json:"text"`
								Number *float64 `json:"number"`
								Date   *string  `json:"date"`
								Name   *string  `json:"name"`
								Title  *string  `json:"title"`
								Value  *string  `json:"value"` // multi-select: names, comma-separated
							} `json:"nodes"`
						} `json:"fieldValues"`
					} `json:"nodes"`
				} `json:"projectItems"`
			} `json:"node"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return fmt.Errorf("parse field values: %w", err)
		}
		out := map[string]any{}
		found := false
		for _, item := range resp.Node.ProjectItems.Nodes {
			if item.Project.Number != itemsProjectNum {
				continue
			}
			found = true
			for _, fv := range item.FieldValues.Nodes {
				if fv.Field.Name == "" {
					continue
				}
				switch {
				case fv.Text != nil:
					out[fv.Field.Name] = *fv.Text
				case fv.Number != nil:
					out[fv.Field.Name] = *fv.Number
				case fv.Date != nil:
					out[fv.Field.Name] = *fv.Date
				case fv.Name != nil:
					out[fv.Field.Name] = *fv.Name
				case fv.Title != nil:
					out[fv.Field.Name] = *fv.Title
				case fv.Value != nil:
					out[fv.Field.Name] = *fv.Value
				}
			}
		}
		if !found {
			return fmt.Errorf("issue #%d is not an item in project %d", issueNum, itemsProjectNum)
		}
		b, _ := json.Marshal(out)
		return printData("items.get", b)
	},
}

var itemsSetCmd = &cobra.Command{
	Use:   "set <issue-number>",
	Short: "Set field values on a project item",
	Long: `Set one or more field values on an issue in a project board.
Auto-resolves field names to IDs and option names to option IDs.

Examples:
  gx items set 123 --project-number 1 --status "In Progress"
  gx items set 123 --project-number 1 --priority "High" --points 5
  gx items set 123 --project-number 1 --iteration "Sprint 1"
  gx items set 123 --project-number 1 --field "Component" --value "API"`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}

		issueNum, err := parseNumber(args[0])
		if err != nil {
			return err
		}

		if err := refuseEmptyFlags(cmd, "status", "priority", "iteration", "field"); err != nil {
			return err
		}
		if slices.ContainsFunc(itemsValues, isBlank) {
			return invalidInput("--value has a blank value (an unset shell variable?): to erase a field use 'gx items clear %d --project-number %d --field <name>'", issueNum, itemsProjectNum)
		}
		if len(itemsFields) != len(itemsValues) {
			return invalidInput("--field and --value must be repeated the same number of times (%d field(s), %d value(s))", len(itemsFields), len(itemsValues))
		}
		bf := boardFields{
			Status:    itemsStatus,
			Priority:  itemsPriority,
			Points:    changedFloat(cmd, "points", itemsPoints),
			Iteration: itemsIteration,
			Fields:    itemsFields,
			Values:    itemsValues,
		}
		if !bf.any() {
			return fmt.Errorf("no fields to update; use --status, --priority, --points, --iteration, or --field/--value")
		}

		// Get project ID
		projectID, err := c.ProjectNodeID(context.Background(), itemsProjectNum)
		if err != nil {
			return err
		}

		// Get all fields for auto-resolution, before the first write
		fields, err := getProjectFields(c, itemsProjectNum)
		if err != nil {
			return err
		}
		writes, err := bf.resolve(fields)
		if err != nil {
			return err
		}

		itemID, err := findProjectItemID(c, projectID, issueNum)
		if err != nil {
			if !itemsAddIfMissing {
				return fmt.Errorf("issue #%d not found in project %d (use --add-if-missing to add it): %w", issueNum, itemsProjectNum, err)
			}
			issueID, idErr := c.IssueNodeID(context.Background(), issueNum)
			if idErr != nil {
				return idErr
			}
			itemID, err = addProjectItem(c, projectID, issueID)
			if err != nil {
				return fmt.Errorf("add issue #%d to project %d: %w", issueNum, itemsProjectNum, err)
			}
		}

		if err := setFields(c, projectID, itemID, writes); err != nil {
			return err
		}

		if !quietFlag {
			fmt.Fprintf(os.Stderr, "updated %d field(s) on #%d\n", len(writes), issueNum)
		}
		return nil
	},
}

var itemsClearCmd = &cobra.Command{
	Use:   "clear <issue-number>",
	Short: "Clear a field value on a project item",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		issueNum, _ := parseNumber(args[0])
		projectID, err := c.ProjectNodeID(context.Background(), itemsProjectNum)
		if err != nil {
			return err
		}
		itemID, err := findProjectItemID(c, projectID, issueNum)
		if err != nil {
			return err
		}
		fields, err := getProjectFields(c, itemsProjectNum)
		if err != nil {
			return err
		}
		fieldID := resolveFieldID(fields, itemsClearField)
		if fieldID == "" {
			return fmt.Errorf("field %q not found", itemsClearField)
		}

		query := fmt.Sprintf(`mutation {
			clearProjectV2ItemFieldValue(input: {projectId: %q, itemId: %q, fieldId: %q}) {
				projectV2Item { id }
			}
		}`, projectID, itemID, fieldID)
		if _, err := c.GraphQL(context.Background(), query, nil); err != nil {
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "cleared %s on #%d\n", itemsClearField, issueNum)
		}
		return nil
	},
}

var itemsArchiveCmd = &cobra.Command{
	Use:   "archive <issue-number>",
	Short: "Archive a project item",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		issueNum, _ := parseNumber(args[0])
		projectID, err := c.ProjectNodeID(context.Background(), itemsProjectNum)
		if err != nil {
			return err
		}
		itemID, err := findProjectItemID(c, projectID, issueNum)
		if err != nil {
			return err
		}
		query := fmt.Sprintf(`mutation {
			archiveProjectV2Item(input: {projectId: %q, itemId: %q}) {
				item { id }
			}
		}`, projectID, itemID)
		if _, err := c.GraphQL(context.Background(), query, nil); err != nil {
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "archived #%d from project\n", issueNum)
		}
		return nil
	},
}

// --- helper types and functions ---

type fieldOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type fieldIteration struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type projectField struct {
	ID         string
	Name       string
	DataType   string
	Options    []fieldOption
	Iterations []fieldIteration
}

func getProjectFields(c *client.Client, projectNum int) ([]projectField, error) {
	query := fmt.Sprintf(`{
		organization(login: %q) {
			projectV2(number: %d) {
				fields(first: 50) {
					nodes {
						... on ProjectV2Field { id name dataType }
						... on ProjectV2SingleSelectField { id name dataType options { id name } }
						... on ProjectV2MultiSelectField { id name dataType options: multiSelectOptions { id name } }
						... on ProjectV2IterationField { id name dataType configuration { iterations { id title } } }
					}
				}
			}
		}
	}`, c.Owner(), projectNum)

	data, err := c.GraphQL(context.Background(), query, nil)
	if err != nil {
		return nil, err
	}

	var resp struct {
		Organization struct {
			ProjectV2 struct {
				Fields struct {
					Nodes []json.RawMessage `json:"nodes"`
				} `json:"fields"`
			} `json:"projectV2"`
		} `json:"organization"`
	}
	_ = json.Unmarshal(data, &resp)

	var fields []projectField
	for _, raw := range resp.Organization.ProjectV2.Fields.Nodes {
		var f struct {
			ID            string        `json:"id"`
			Name          string        `json:"name"`
			DataType      string        `json:"dataType"`
			Options       []fieldOption `json:"options"`
			Configuration *struct {
				Iterations []fieldIteration `json:"iterations"`
			} `json:"configuration"`
		}
		_ = json.Unmarshal(raw, &f)
		if f.ID == "" {
			continue
		}
		pf := projectField{
			ID: f.ID, Name: f.Name, DataType: f.DataType,
			Options: f.Options,
		}
		if f.Configuration != nil {
			pf.Iterations = f.Configuration.Iterations
		}
		fields = append(fields, pf)
	}
	return fields, nil
}

func resolveFieldID(fields []projectField, name string) string {
	for _, f := range fields {
		if equalsIgnoreCase(f.Name, name) {
			return f.ID
		}
	}
	return ""
}

func resolveOptionID(fields []projectField, fieldName, optionName string) (string, string) {
	for _, f := range fields {
		if !equalsIgnoreCase(f.Name, fieldName) {
			continue
		}
		for _, o := range f.Options {
			if equalsIgnoreCase(o.Name, optionName) {
				return f.ID, o.ID
			}
		}
	}
	return "", ""
}

func resolveIterationID(fields []projectField, iterTitle string) (string, string) {
	for _, f := range fields {
		for _, it := range f.Iterations {
			if equalsIgnoreCase(it.Title, iterTitle) {
				return f.ID, it.ID
			}
		}
	}
	return "", ""
}

func equalsIgnoreCase(a, b string) bool {
	return strings.EqualFold(a, b)
}

// fieldWrite is a project field value ready to send: names already resolved.
type fieldWrite struct {
	name    string // as shown in an error
	fieldID string
	value   string // fields of a ProjectV2FieldValue
}

// customFieldWrite resolves one project field by name, dispatching on the
// field's declared DataType so errors are precise (e.g. a bad single-select
// option reports "option not found" instead of an opaque type error).
func customFieldWrite(fields []projectField, name, value string) (fieldWrite, error) {
	var f *projectField
	for i := range fields {
		if strings.EqualFold(fields[i].Name, name) {
			f = &fields[i]
			break
		}
	}
	if f == nil {
		return fieldWrite{}, fmt.Errorf("field %q not found", name)
	}
	switch f.DataType {
	case "SINGLE_SELECT":
		return optionWrite(fields, name, value)
	case "MULTI_SELECT":
		return multiSelectWrite(*f, value)
	case "NUMBER":
		num, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fieldWrite{}, fmt.Errorf("field %q expects a number, got %q", name, value)
		}
		return numberWrite(fields, name, num)
	case "TEXT":
		return fieldWrite{name, f.ID, "text: " + client.String(value)}, nil
	case "DATE":
		if !validDate(value) {
			return fieldWrite{}, fmt.Errorf("field %q expects a date as YYYY-MM-DD, got %q", name, value)
		}
		return fieldWrite{name, f.ID, fmt.Sprintf("date: %q", value)}, nil
	case "ITERATION":
		// Only this field: another one may have an iteration with the same title.
		return iterationWrite([]projectField{*f}, value)
	default:
		return fieldWrite{}, fmt.Errorf("field %q has unsupported type %q", name, f.DataType)
	}
}

func validDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// addProjectItem adds an issue (by node ID) to a project and returns the new item ID.
func addProjectItem(c *client.Client, projectID, issueID string) (string, error) {
	query := fmt.Sprintf(`mutation {
		addProjectV2ItemById(input: {projectId: %q, contentId: %q}) {
			item { id }
		}
	}`, projectID, issueID)
	data, err := c.GraphQL(context.Background(), query, nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		AddProjectV2ItemById struct {
			Item struct {
				ID string `json:"id"`
			} `json:"item"`
		} `json:"addProjectV2ItemById"`
	}
	_ = json.Unmarshal(data, &resp)
	return resp.AddProjectV2ItemById.Item.ID, nil
}

// boardFields is the set of project-board values that can be applied at issue
// creation time via `issues create --project-number ...`.
type boardFields struct {
	Status    string
	Priority  string
	Points    *float64 // nil = not given
	Iteration string
	Fields    []string
	Values    []string
}

// changedFloat returns v when the flag was given, nil otherwise: 0 is a value.
func changedFloat(cmd *cobra.Command, name string, v float64) *float64 {
	if !cmd.Flags().Changed(name) {
		return nil
	}
	return &v
}

// resolve turns the values into writes, or fails without having sent anything.
func (b boardFields) resolve(fields []projectField) ([]fieldWrite, error) {
	var writes []fieldWrite
	var err error
	add := func(what string, w fieldWrite, e error) {
		if e != nil && err == nil {
			err = fmt.Errorf("set %s: %w", what, e)
		}
		writes = append(writes, w)
	}
	if b.Status != "" {
		w, e := optionWrite(fields, "Status", b.Status)
		add("status", w, e)
	}
	if b.Priority != "" {
		w, e := optionWrite(fields, "Priority", b.Priority)
		add("priority", w, e)
	}
	if b.Points != nil {
		w, e := numberWrite(fields, "Story Points", *b.Points)
		add("points", w, e)
	}
	if b.Iteration != "" {
		w, e := iterationWrite(fields, b.Iteration)
		add("iteration", w, e)
	}
	for i, name := range b.Fields {
		w, e := customFieldWrite(fields, name, b.Values[i])
		add(strconv.Quote(name), w, e)
	}
	return writes, err
}

func (b boardFields) any() bool {
	return b.Status != "" || b.Priority != "" || b.Points != nil || b.Iteration != "" || len(b.Fields) > 0
}

// addToBoardAndSet adds a freshly-created issue to a project board and applies
// the resolved field values in one shot. Used by `issues create`.
func addToBoardAndSet(c *client.Client, projectID, issueID string, writes []fieldWrite) error {
	itemID, err := addProjectItem(c, projectID, issueID)
	if err != nil {
		return err
	}
	if itemID == "" {
		return fmt.Errorf("added to project but no item id returned")
	}
	return setFields(c, projectID, itemID, writes)
}

func findProjectItemID(c *client.Client, projectID string, issueNum int) (string, error) {
	issueID, err := c.IssueNodeID(context.Background(), issueNum)
	if err != nil {
		return "", err
	}

	// Query the issue's projectItems directly — O(1) regardless of project size.
	// This avoids the old approach of scanning all project items (which broke at >100).
	query := fmt.Sprintf(`{
		node(id: %q) {
			... on Issue {
				projectItems(first: 50) {
					nodes {
						id
						project { id }
					}
				}
			}
		}
	}`, issueID)

	data, err := c.GraphQL(context.Background(), query, nil)
	if err != nil {
		return "", err
	}

	var resp struct {
		Node struct {
			ProjectItems struct {
				Nodes []struct {
					ID      string `json:"id"`
					Project struct {
						ID string `json:"id"`
					} `json:"project"`
				} `json:"nodes"`
			} `json:"projectItems"`
		} `json:"node"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return "", fmt.Errorf("parse project items: %w", err)
	}

	for _, item := range resp.Node.ProjectItems.Nodes {
		if item.Project.ID == projectID {
			return item.ID, nil
		}
	}
	return "", fmt.Errorf("issue not found in project")
}

// setFields sends the writes in order and stops at the first failure.
func setFields(c *client.Client, projectID, itemID string, writes []fieldWrite) error {
	for _, w := range writes {
		query := fmt.Sprintf(`mutation {
		updateProjectV2ItemFieldValue(input: {
			projectId: %q, itemId: %q, fieldId: %q,
			value: {%s}
		}) { projectV2Item { id } }
	}`, projectID, itemID, w.fieldID, w.value)
		if _, err := c.GraphQL(context.Background(), query, nil); err != nil {
			return fmt.Errorf("set %q: %w", w.name, err)
		}
	}
	return nil
}

func optionWrite(fields []projectField, fieldName, value string) (fieldWrite, error) {
	fieldID, optionID := resolveOptionID(fields, fieldName, value)
	if fieldID == "" || optionID == "" {
		return fieldWrite{}, fmt.Errorf("field %q option %q not found", fieldName, value)
	}
	return fieldWrite{fieldName, fieldID, fmt.Sprintf("singleSelectOptionId: %q", optionID)}, nil
}

// multiSelectWrite replaces the options of a multi-select field. value is
// one option name or several separated by commas; a name that contains a comma
// is recognised when it is the whole value.
func multiSelectWrite(f projectField, value string) (fieldWrite, error) {
	field := []projectField{f}
	names := strings.Split(value, ",")
	if _, id := resolveOptionID(field, f.Name, value); id != "" {
		names = []string{value}
	}
	ids := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		_, id := resolveOptionID(field, f.Name, name)
		if id == "" {
			return fieldWrite{}, fmt.Errorf("field %q option %q not found", f.Name, name)
		}
		ids = append(ids, strconv.Quote(id))
	}
	return fieldWrite{f.Name, f.ID, fmt.Sprintf("multiSelectOptionIds: [%s]", strings.Join(ids, ", "))}, nil
}

func numberWrite(fields []projectField, fieldName string, value float64) (fieldWrite, error) {
	fieldID := resolveFieldID(fields, fieldName)
	if fieldID == "" {
		return fieldWrite{}, fmt.Errorf("field %q not found", fieldName)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fieldWrite{}, fmt.Errorf("field %q expects a finite number", fieldName)
	}
	return fieldWrite{fieldName, fieldID, "number: " + strconv.FormatFloat(value, 'f', -1, 64)}, nil
}

func iterationWrite(fields []projectField, iterTitle string) (fieldWrite, error) {
	fieldID, iterID := resolveIterationID(fields, iterTitle)
	if fieldID == "" || iterID == "" {
		return fieldWrite{}, fmt.Errorf("iteration %q not found", iterTitle)
	}
	return fieldWrite{"iteration", fieldID, fmt.Sprintf("iterationId: %q", iterID)}, nil
}
