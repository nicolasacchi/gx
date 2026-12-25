package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nicolasacchi/gx/internal/client"
	"github.com/spf13/cobra"
)

// Artifact types, as the REST API names them.
const (
	artifactGeneric = "generic"
	artifactPlan    = "plan"
	artifactLink    = "link"
	artifactHTML    = "embedded_html"
)

// maxArtifactPage is the largest page the artifact endpoints serve.
const maxArtifactPage = 100

var (
	artifactType     string
	artifactName     string
	artifactBody     string
	artifactBodyFile string
	artifactWithBody bool
	artifactBodyOnly bool
)

func init() {
	rootCmd.AddCommand(artifactsCmd)
	artifactsCmd.AddCommand(artifactsListCmd, artifactsGetCmd, artifactsCreateCmd, artifactsEditCmd, artifactsDeleteCmd)

	artifactsListCmd.Flags().StringVar(&artifactType, "type", "", "Only artifacts of this type: generic, plan, link, embedded_html")
	artifactsListCmd.Flags().BoolVar(&artifactWithBody, "with-body", false, "Include each artifact's body (left out by default, only its size is shown)")

	artifactsGetCmd.Flags().BoolVar(&artifactBodyOnly, "body-only", false, "Write only the body to stdout, byte for byte (no JSON, no added newline)")

	artifactsCreateCmd.Flags().StringVar(&artifactType, "type", "", "Type for documents: generic, plan, embedded_html (default: from the file extension)")
	artifactsCreateCmd.Flags().StringVar(&artifactName, "name", "", "Name, when creating one artifact (default: the file name, or the URL's host)")
	artifactsCreateCmd.Flags().StringVar(&artifactBody, "body", "", "Content of a single document (needs --name)")
	artifactsCreateCmd.Flags().StringVar(&artifactBodyFile, "body-file", "", "Read a single document from file (- = stdin, needs --name)")

	artifactsEditCmd.Flags().StringVar(&artifactName, "name", "", "New name")
	artifactsEditCmd.Flags().StringVar(&artifactBody, "body", "", "New content (for a link, the new URL)")
	artifactsEditCmd.Flags().StringVar(&artifactBodyFile, "body-file", "", "Read new content from file (- = stdin)")
}

var artifactsCmd = &cobra.Command{
	Use:   "artifacts",
	Short: "Manage issue artifacts (Markdown/HTML documents and links attached to an issue)",
	Long: `Manage the artifacts of an issue: Markdown documents (generic, plan), HTML
documents (embedded_html) and links, each with a number within the issue and a
version history. Pull requests have no artifacts.

For images and videos inside a body or comment, see 'gx attachments'.`,
}

var artifactsListCmd = &cobra.Command{
	Use:   "list <issue-number>",
	Short: "List an issue's artifacts (sizes, not bodies)",
	Long: `List an issue's artifacts in number order, up to --limit (0 = all). The body is
left out and its size in bytes is shown instead; --with-body includes it.

Examples:
  gx artifacts list 123
  gx artifacts list 123 --type plan --jq '#.number'`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		issue, err := positiveNumber("issue", args[0])
		if err != nil {
			return err
		}
		if err := checkArtifactType(artifactType, artifactGeneric, artifactPlan, artifactLink, artifactHTML); err != nil {
			return err
		}
		c, err := getClient()
		if err != nil {
			return err
		}
		artifacts, more, err := listArtifacts(c, issue, artifactType, limitFlag)
		if err != nil {
			return err
		}
		if len(artifacts) == 0 {
			// The endpoint answers an empty list for a pull request.
			if err := checkIsIssue(c, issue); err != nil {
				return err
			}
		}
		note := ""
		if more {
			note = fmt.Sprintf(" (stopped at --limit %d, there are more)", limitFlag)
		}
		fmt.Fprintf(os.Stderr, "artifacts: %d%s\n", len(artifacts), note)

		rows := make([]map[string]any, 0, len(artifacts))
		for _, a := range artifacts {
			row := a.row()
			if artifactWithBody {
				row["body"] = a.Body
			}
			rows = append(rows, row)
		}
		out, _ := json.Marshal(rows)
		return printData("artifacts.list", out)
	},
}

var artifactsGetCmd = &cobra.Command{
	Use:   "get <issue-number> <artifact-number>",
	Short: "Show one artifact with its body and version history",
	Long: `Show one artifact: its fields, its body and its versions (newest first, up to
--limit, without their bodies). GitHub serves at most 100 versions here, so
--limit 0 or above 100 shows 100; versions_total is the full count.

--body-only writes just the body to stdout, unchanged, so a document can be read
back, edited and saved again.

Examples:
  gx artifacts get 123 2
  gx artifacts get 123 2 --body-only > plan.md
  gx artifacts edit 123 2 --body-file plan.md`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		issue, number, err := artifactArgs(args)
		if err != nil {
			return err
		}
		if artifactBodyOnly && (jsonFlag || jqFlag != "") {
			return invalidInput("--body-only prints raw text: it cannot be combined with --json or --jq")
		}
		c, err := getClient()
		if err != nil {
			return err
		}
		versions := maxArtifactPage
		switch {
		case artifactBodyOnly:
			versions = 1
		case limitFlag > 0 && limitFlag < maxArtifactPage:
			versions = limitFlag
		}
		d, err := getArtifact(c, issue, number, versions)
		if err != nil {
			var apiErr *client.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				// Say so when the number is a pull request's.
				if prErr := checkIsIssue(c, issue); prErr != nil {
					return prErr
				}
			}
			return err
		}
		if artifactBodyOnly {
			_, err := io.WriteString(os.Stdout, d.Artifact.Body)
			return err
		}
		row := d.Artifact.row()
		row["body"] = d.Artifact.Body
		history := make([]map[string]any, 0, len(d.Versions))
		for _, v := range d.Versions {
			history = append(history, map[string]any{
				"version":    v.Version,
				"name":       v.Name,
				"size":       len(v.Body),
				"actor":      v.Actor.login(),
				"created_at": v.CreatedAt,
			})
		}
		row["versions"] = history
		row["versions_total"] = d.TotalCount
		if d.HasNextPage {
			fmt.Fprintf(os.Stderr, "versions: showing the newest %d of %d\n", len(history), d.TotalCount)
		}
		out, _ := json.Marshal(row)
		return printData("", out)
	},
}

var artifactsCreateCmd = &cobra.Command{
	Use:   "create <issue-number> [<file> | <url>]...",
	Short: "Attach documents and links to an issue",
	Long: `Create one artifact per file or URL, in order, or a single document from --body or
--body-file (- reads stdin).

Types: a .html/.htm file becomes embedded_html, an http(s) URL becomes a link and
any other text becomes generic (Markdown). --type sets the type of every document
instead; it cannot be used with URLs.

Names: --name (one artifact only), else the file name without the characters
GitHub does not accept in a name ("plan (1).md" → "plan 1.md"), else the URL's host.

Every input is read and checked first: a missing, empty or binary/non-UTF-8 file
exits 3 and nothing is created. So does a symlink, unless link and target are both
Markdown (.md, .markdown) or both HTML (.html, .htm) files. If GitHub then refuses
one of several, gx stops there and lists on stderr what was created and what was
not.

A URL is stored as given, but gx shows it without user name, password, query
values and fragment, also under --dry-run and in the output's source.

Examples:
  gx artifacts create 123 plan.md report.html https://example.com/dashboard
  gx artifacts create 123 plan.md --type plan --name "Rollout plan"
  make report | gx artifacts create 123 --body-file - --name "Report"
  gx artifacts create 123 plan.md --dry-run`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		issue, err := positiveNumber("issue", args[0])
		if err != nil {
			return err
		}
		inputs, err := planArtifacts(cmd, args[1:])
		if err != nil {
			return err
		}
		c, err := getClient()
		if err != nil {
			return err
		}
		if err := checkIsIssue(c, issue); err != nil {
			return err
		}
		rows, err := createArtifacts(c, issue, inputs)
		if err != nil {
			return err
		}
		out, _ := json.Marshal(rows)
		return printData("artifacts.create", out)
	},
}

var artifactsEditCmd = &cobra.Command{
	Use:   "edit <issue-number> <artifact-number>",
	Short: "Rename an artifact or replace its content",
	Long: `Save a new version of an artifact with --name, --body/--body-file, or both. What
is not given stays as it is. The type cannot change: a link's new content must be
an http(s) URL.

Examples:
  gx artifacts edit 123 2 --name "Rollout plan v2"
  gx artifacts edit 123 2 --body-file plan.md
  gx artifacts edit 123 3 --body https://example.com/new`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		issue, number, err := artifactArgs(args)
		if err != nil {
			return err
		}
		nameSet := cmd.Flags().Changed("name")
		body, bodySet, err := artifactBodyInput(cmd)
		if err != nil {
			return err
		}
		if !nameSet && !bodySet {
			return invalidInput("provide --name, --body or --body-file")
		}
		if nameSet && strings.TrimSpace(artifactName) == "" {
			return invalidInput("--name cannot be blank")
		}
		c, err := getClient()
		if err != nil {
			return err
		}
		current, err := findArtifact(c, issue, number)
		if err != nil {
			return err
		}
		if bodySet && current.Type == artifactLink {
			u, ok := httpURL(body)
			if !ok {
				return invalidInput("artifact %d is a link: its new content must be an http(s) URL", number)
			}
			body = u
		}

		payload := map[string]any{}
		note := fmt.Sprintf("target: %s/%s#%d artifact %d, type: %s, name: %q", c.Owner(), c.Repo(), issue, number, current.Type, current.Name)
		if nameSet {
			payload["name"] = artifactName
			note += fmt.Sprintf(" → %q", artifactName)
		}
		note += fmt.Sprintf(", size: %d bytes", len(current.Body))
		if bodySet {
			payload["body"] = body
			note += fmt.Sprintf(" → %d bytes", len(body))
		}
		data, err := c.WriteNoted(context.Background(), http.MethodPatch, artifactPath(issue, number), payload, note)
		if errors.Is(err, client.ErrDryRun) {
			return err
		}
		var updated *artifact
		if err == nil {
			updated, err = decodeArtifact(data)
		}
		if err != nil {
			if mayHaveApplied(err) {
				fmt.Fprintf(os.Stderr, "note: the change may have been applied anyway, check before repeating it with: gx artifacts get %d %d\n", issue, number)
			}
			if bodySet && current.Type == artifactLink {
				err = hideURL(err, body)
			}
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "artifact %d on #%d edited\n", number, issue)
		}
		out, _ := json.Marshal(updated.row())
		return printData("artifacts.list", out)
	},
}

var artifactsDeleteCmd = &cobra.Command{
	Use:   "delete <issue-number> <artifact-number>",
	Short: "Permanently delete an artifact (needs --yes)",
	Long: `Permanently delete an artifact and its version history: GitHub cannot restore it.
Needs --yes (exit 6 otherwise); --dry-run shows what would be deleted.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		issue, number, err := artifactArgs(args)
		if err != nil {
			return err
		}
		c, err := getClient()
		if err != nil {
			return err
		}
		if !dryRun() {
			if err := requireConfirm(fmt.Sprintf("deleting artifact %d of issue #%d", number, issue)); err != nil {
				return err
			}
		}
		a, err := findArtifact(c, issue, number)
		if err != nil {
			return err
		}
		note := fmt.Sprintf("target: %s/%s#%d artifact %d, type: %s, name: %q, size: %d bytes",
			c.Owner(), c.Repo(), issue, number, a.Type, a.Name, len(a.Body))
		if _, err := c.WriteNoted(context.Background(), http.MethodDelete, artifactPath(issue, number), nil, note); err != nil {
			if errors.Is(err, client.ErrDryRun) || !mayHaveApplied(err) {
				return err
			}
			var apiErr *client.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
				// It was found just above, so this is not "never existed".
				gone := *apiErr
				gone.Message = fmt.Sprintf("artifact %d of #%d existed before this command: its first attempt got no clear answer and may have deleted it, the retry got %q",
					number, issue, apiErr.Message)
				return &gone
			}
			fmt.Fprintf(os.Stderr, "note: artifact %d may have been deleted anyway, check with: gx artifacts list %d\n", number, issue)
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "artifact %d (%s) deleted from #%d\n", number, a.Name, issue)
		}
		return nil
	},
}

// actor is a GitHub account in an artifact response; null for a deleted one.
type actor struct {
	Login string `json:"login"`
}

func (a *actor) login() string {
	if a == nil {
		return ""
	}
	return a.Login
}

type artifact struct {
	Number      int    `json:"number"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	Description string `json:"description"`
	HTMLURL     string `json:"html_url"`
	Creator     *actor `json:"creator"`
	UpdatedBy   *actor `json:"updated_by_actor"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// artifactDetail is the answer of GET .../artifacts/{number}.
type artifactDetail struct {
	Artifact *artifact `json:"artifact"`
	Versions []struct {
		Version   int    `json:"version"`
		Name      string `json:"name"`
		Body      string `json:"body"`
		Actor     *actor `json:"actor"`
		CreatedAt string `json:"created_at"`
	} `json:"versions"`
	HasNextPage bool `json:"has_next_page"`
	TotalCount  int  `json:"total_count"`
}

// row is the artifact without body and body_html, which can be whole
// documents: only the body's size is kept.
func (a artifact) row() map[string]any {
	row := map[string]any{
		"number":     a.Number,
		"type":       a.Type,
		"name":       a.Name,
		"size":       len(a.Body),
		"url":        a.HTMLURL,
		"creator":    a.Creator.login(),
		"updated_by": a.UpdatedBy.login(),
		"created_at": a.CreatedAt,
		"updated_at": a.UpdatedAt,
	}
	if a.Description != "" {
		d := []rune(a.Description)
		if len(d) > 200 {
			d = append(d[:197], []rune("...")...)
		}
		row["description"] = string(d)
	}
	return row
}

// invalidInput is a client-side validation error (exit 3).
func invalidInput(format string, a ...any) error {
	return &client.APIError{Kind: "validation", Detail: fmt.Sprintf(format, a...)}
}

// refuseEmptyFlags fails when one of the named flags was given an empty value,
// which gx would otherwise leave out of the request and still report success.
func refuseEmptyFlags(cmd *cobra.Command, names ...string) error {
	for _, name := range names {
		f := cmd.Flags().Lookup(name)
		empty := ""
		if f.Value.Type() == "stringSlice" {
			empty = "[]"
		}
		if f.Changed && f.Value.String() == empty {
			return invalidInput("--%s is empty: give a value or leave it out", name)
		}
	}
	return nil
}

func positiveNumber(what, s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, invalidInput("invalid %s number: %q", what, redactURL(s))
	}
	return n, nil
}

func artifactArgs(args []string) (issue, number int, err error) {
	if issue, err = positiveNumber("issue", args[0]); err != nil {
		return 0, 0, err
	}
	number, err = positiveNumber("artifact", args[1])
	return issue, number, err
}

func checkArtifactType(t string, allowed ...string) error {
	if t == "" || slices.Contains(allowed, t) {
		return nil
	}
	hint := ""
	if t == artifactLink {
		hint = "; a link is created from a URL argument"
	}
	return invalidInput("invalid --type %q (one of: %s)%s", t, strings.Join(allowed, ", "), hint)
}

func artifactsPath(issue int) string { return fmt.Sprintf("issues/%d/artifacts", issue) }

func artifactPath(issue, number int) string {
	return fmt.Sprintf("%s/%d", artifactsPath(issue), number)
}

// checkIsIssue refuses a pull request (the artifact endpoints are for issues
// only) and an issue that was transferred, whose lookup is redirected.
func checkIsIssue(c *client.Client, number int) error {
	raw, err := c.Get(context.Background(), fmt.Sprintf("issues/%d", number), nil)
	if err != nil {
		return err
	}
	if isPullRequest(raw) {
		return invalidInput("%s/%s#%d is a pull request: artifacts exist only on issues", c.Owner(), c.Repo(), number)
	}
	var got struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return fmt.Errorf("unexpected issue response: %w", err)
	}
	if got.Number != number {
		return invalidInput("%s/%s#%d was moved to %s: use that issue", c.Owner(), c.Repo(), number, got.HTMLURL)
	}
	return nil
}

// listArtifacts pages until limit artifacts are collected (limit <= 0 means
// all) or a page comes back short: the endpoint sends no Link header or total.
// It asks for one artifact over the limit, so that more tells whether others
// exist.
func listArtifacts(c *client.Client, issue int, artifactType string, limit int) (all []artifact, more bool, err error) {
	perPage := maxArtifactPage
	if limit > 0 && limit < perPage {
		perPage = limit + 1
	}
	for page := 1; ; page++ {
		q := url.Values{"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
		if artifactType != "" {
			q.Set("type", artifactType)
		}
		data, err := c.Get(context.Background(), artifactsPath(issue), q)
		if err != nil {
			return nil, false, err
		}
		var items []artifact
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, false, fmt.Errorf("unexpected artifacts response: %w", err)
		}
		all = append(all, items...)
		if limit > 0 && len(all) > limit {
			return all[:limit], true, nil
		}
		if len(items) < perPage {
			return all, false, nil
		}
	}
}

func getArtifact(c *client.Client, issue, number, versions int) (*artifactDetail, error) {
	data, err := c.Get(context.Background(), artifactPath(issue, number), url.Values{"per_page": {strconv.Itoa(versions)}})
	if err != nil {
		return nil, err
	}
	var d artifactDetail
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("unexpected artifact response: %w", err)
	}
	if d.Artifact == nil {
		// The API reference also allows the bare artifact here.
		if d.Artifact, err = decodeArtifact(data); err != nil {
			return nil, err
		}
	}
	return &d, nil
}

// findArtifact looks up the artifact a write is about, after making sure the
// number is an issue's.
func findArtifact(c *client.Client, issue, number int) (*artifact, error) {
	if err := checkIsIssue(c, issue); err != nil {
		return nil, err
	}
	d, err := getArtifact(c, issue, number, 1)
	if err != nil {
		return nil, err
	}
	return d.Artifact, nil
}

func decodeArtifact(data json.RawMessage) (*artifact, error) {
	var a artifact
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("unexpected artifact response: %w", err)
	}
	if a.Number == 0 {
		return nil, errors.New("unexpected artifact response: no artifact number")
	}
	return &a, nil
}

// artifactInput is one artifact to create, read and validated.
type artifactInput struct {
	source string // for display: the file, the redacted URL, "stdin" or "--body"
	kind   string
	name   string
	body   string
}

// planArtifacts turns create's arguments and flags into artifacts, reading and
// checking every one of them. It makes no request.
func planArtifacts(cmd *cobra.Command, sources []string) ([]artifactInput, error) {
	if err := checkArtifactType(artifactType, artifactGeneric, artifactPlan, artifactHTML); err != nil {
		return nil, err
	}
	nameSet := cmd.Flags().Changed("name")
	if nameSet && strings.TrimSpace(artifactName) == "" {
		return nil, invalidInput("--name cannot be blank")
	}
	bodyGiven := cmd.Flags().Changed("body") || cmd.Flags().Changed("body-file")
	switch {
	case bodyGiven && len(sources) > 0:
		return nil, invalidInput("give files/URLs or --body/--body-file, not both")
	case !bodyGiven && len(sources) == 0:
		return nil, invalidInput("provide a file, a URL, --body or --body-file")
	case nameSet && len(sources) > 1:
		return nil, invalidInput("--name works with one artifact, %d were given", len(sources))
	}

	if bodyGiven {
		body, _, err := artifactBodyInput(cmd)
		if err != nil {
			return nil, err
		}
		in := artifactInput{source: "--body", name: artifactName, body: body}
		switch artifactBodyFile {
		case "":
		case "-":
			in.source = "stdin"
		default:
			in.source = artifactBodyFile
		}
		if !nameSet {
			if in.source != artifactBodyFile {
				return nil, invalidInput("--name is required with --body and --body-file -")
			}
			if in.name, err = nameFromFile(artifactBodyFile); err != nil {
				return nil, err
			}
		}
		in.kind = documentType(artifactBodyFile)
		return []artifactInput{in}, nil
	}

	inputs := make([]artifactInput, 0, len(sources))
	for _, s := range sources {
		in := artifactInput{source: s, name: artifactName}
		var err error
		switch {
		case looksLikeURL(s):
			u, ok := httpURL(s)
			if !ok {
				return nil, invalidInput("invalid URL %q: a link needs an http(s) URL with a host and no spaces", redactURL(s))
			}
			if artifactType != "" {
				return nil, invalidInput("--type applies to documents: %s is a URL and is always a link", redactURL(s))
			}
			in.source, in.kind, in.body = redactURL(u), artifactLink, u
			if !nameSet {
				parsed, _ := url.Parse(u) // httpURL parsed it already
				in.name = parsed.Hostname()
			}
		case s == "-":
			return nil, invalidInput("to read stdin use --body-file - with --name")
		default:
			in.kind = documentType(s)
			if in.body, err = readDocument(s); err != nil {
				return nil, err
			}
			if !nameSet {
				if in.name, err = nameFromFile(s); err != nil {
					return nil, err
				}
			}
		}
		inputs = append(inputs, in)
	}
	return inputs, nil
}

// createArtifacts creates the artifacts in order and returns one row for each.
// It stops at the first failure, reporting what exists by then. Under --dry-run
// the client's guard stops each request, so all of them are shown.
func createArtifacts(c *client.Client, issue int, inputs []artifactInput) ([]map[string]any, error) {
	rows := make([]map[string]any, 0, len(inputs))
	var done []string
	for i, in := range inputs {
		note := fmt.Sprintf("target: %s/%s#%d, type: %s, name: %q, size: %d bytes, from: %s",
			c.Owner(), c.Repo(), issue, in.kind, in.name, len(in.body), in.source)
		data, err := c.WriteNoted(context.Background(), http.MethodPost, artifactsPath(issue),
			map[string]any{"type": in.kind, "name": in.name, "body": in.body}, note)
		if errors.Is(err, client.ErrDryRun) {
			continue
		}
		var created *artifact
		if err == nil {
			created, err = decodeArtifact(data)
		}
		if err != nil {
			reportPartialCreate(issue, done, inputs[i:], err)
			if in.kind == artifactLink {
				err = hideURL(err, in.body)
			}
			return nil, err
		}
		row := created.row()
		row["source"] = in.source
		rows = append(rows, row)
		done = append(done, fmt.Sprintf("%s → artifact %d %s", in.source, created.Number, created.HTMLURL))
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "artifact %d (%s) created on #%d\n", created.Number, created.Name, issue)
		}
	}
	if c.DryRun() {
		return nil, client.ErrDryRun
	}
	return rows, nil
}

// reportPartialCreate says on stderr what a failed create left behind: rest
// starts with the input that failed.
func reportPartialCreate(issue int, done []string, rest []artifactInput, err error) {
	if len(done) > 0 {
		fmt.Fprintf(os.Stderr, "note: %d artifact(s) were already created on #%d, do not create them again:\n", len(done), issue)
		for _, d := range done {
			fmt.Fprintf(os.Stderr, "  %s\n", d)
		}
	}
	fmt.Fprintf(os.Stderr, "failed: %s\n", rest[0].source)
	for _, in := range rest[1:] {
		fmt.Fprintf(os.Stderr, "not attempted: %s\n", in.source)
	}
	if mayHaveApplied(err) {
		fmt.Fprintf(os.Stderr, "note: %s may have been created anyway, check with: gx artifacts list %d\n", rest[0].source, issue)
	}
}

// mayHaveApplied reports whether a failed write may have been processed all the
// same: a 5xx, a network error or an unreadable answer, on the last attempt or
// on an earlier one.
func mayHaveApplied(err error) bool {
	var apiErr *client.APIError
	return !errors.As(err, &apiErr) || apiErr.StatusCode >= 500 || apiErr.AfterUnclear
}

// artifactBodyInput returns the content of --body or --body-file and whether
// either was given.
func artifactBodyInput(cmd *cobra.Command) (string, bool, error) {
	bodySet, fileSet := cmd.Flags().Changed("body"), cmd.Flags().Changed("body-file")
	switch {
	case bodySet && fileSet:
		return "", false, invalidInput("give --body or --body-file, not both")
	case bodySet:
		return artifactBody, true, checkDocument("--body", []byte(artifactBody))
	case fileSet && artifactBodyFile == "":
		return "", false, invalidInput("--body-file needs a file name")
	case fileSet:
		body, err := readDocument(artifactBodyFile)
		return body, true, err
	}
	return "", false, nil
}

// readDocument reads a text document from path, or from stdin for "-".
func readDocument(path string) (string, error) {
	var data []byte
	var err error
	label := "stdin"
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		// A mistyped URL ends up here as a file name.
		label = redactURL(path)
		if err := checkSymlink(path); err != nil {
			return "", err
		}
		data, err = os.ReadFile(path)
	}
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err // without the path, which label shows
		}
		return "", invalidInput("cannot read %s: %v", label, err)
	}
	return string(data), checkDocument(label, data)
}

// checkSymlink refuses a symlink to a regular file unless both names say
// Markdown or both say HTML, as attach.Inspect does for images and videos: a
// plan.md planted as a link to a private key or to a configuration file would
// otherwise be published. Any text can be an artifact, so other extensions
// cannot tell a document from a secret. A pipe (<(command)) is not a file on
// disk and passes. So does /dev/stdin, on Linux a symlink to the file that the
// user redirected.
func checkSymlink(path string) error {
	if path == "/dev/stdin" {
		return nil
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return nil // a missing file is reported by the read
	}
	if target, err := os.Stat(path); err != nil || !target.Mode().IsRegular() {
		return nil
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return invalidInput("cannot resolve the symlink %s", path)
	}
	if kind := documentKind(path); kind == "" || kind != documentKind(real) {
		return invalidInput("%s is a symlink to %s: link and target must both be Markdown or both be HTML files; "+
			"refusing to upload it (give the target's own path if you mean it)", path, real)
	}
	return nil
}

// documentKind is the kind of document a file name declares, "" when none.
func documentKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		return "markdown"
	case ".html", ".htm":
		return "html"
	}
	return ""
}

// checkDocument refuses what an artifact cannot hold: nothing, or anything
// that is not UTF-8 text. A PDF can be plain ASCII, so it is named here.
func checkDocument(label string, data []byte) error {
	switch {
	case len(bytes.TrimSpace(data)) == 0:
		return invalidInput("%s is empty", label)
	case !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || bytes.HasPrefix(data, []byte("%PDF-")):
		return invalidInput("%s is binary or not UTF-8 text: an artifact holds a Markdown or HTML document, or a link", label)
	}
	return nil
}

// documentType is --type, or the type the file extension implies.
func documentType(path string) string {
	if artifactType != "" {
		return artifactType
	}
	if documentKind(path) == "html" {
		return artifactHTML
	}
	return artifactGeneric
}

func looksLikeURL(s string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// httpURL returns s trimmed, and whether it is an absolute http(s) URL with a
// host, in printable ASCII without spaces.
func httpURL(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", false
	}
	return s, true
}

// nameFromFile derives an artifact name from a file's base name. gh's client
// documents the server's rule: letters, numbers, accent marks, spaces and
// ". - _", starting and ending with a letter or number. Anything else is
// dropped. A name given with --name is sent as it is.
func nameFromFile(path string) (string, error) {
	alnum := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	name := strings.Map(func(r rune) rune {
		if alnum(r) || unicode.IsMark(r) || strings.ContainsRune(" .-_", r) {
			return r
		}
		return -1
	}, filepath.Base(path))
	name = strings.TrimFunc(name, func(r rune) bool { return !alnum(r) })
	if name == "" {
		return "", invalidInput("cannot derive a name from %s: pass --name", path)
	}
	return name, nil
}
