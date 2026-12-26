package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nicolasacchi/gx/internal/attach"
	"github.com/nicolasacchi/gx/internal/client"
	"github.com/spf13/cobra"
)

// Shared by issues create/edit and comments add/edit.
var (
	attachFiles       []string
	uploadLocalImages bool
)

func init() {
	rootCmd.AddCommand(attachmentsCmd)
	attachmentsCmd.AddCommand(attachmentsUploadCmd)

	for _, c := range []*cobra.Command{issuesCreateCmd, issuesEditCmd, commentsAddCmd, commentsEditCmd} {
		c.Flags().StringArrayVar(&attachFiles, "attach", nil,
			"Upload a local image or video and append its Markdown to the body (repeatable)")
		c.Flags().BoolVar(&uploadLocalImages, "upload-local-images", false,
			"Upload local images/videos referenced as ![alt](path) in the body and replace the paths with their URLs")
	}
}

var attachmentsCmd = &cobra.Command{
	Use:   "attachments",
	Short: "Upload images and videos as GitHub user attachments (undocumented endpoint)",
	Long: `Upload images and videos the way GitHub's web uploader does and get back their
asset URLs.

The endpoint (POST uploads.github.com/user-attachments/assets) is UNDOCUMENTED and
may change. It accepts images and videos only; anything else exits 3 before
uploading. Attach a Markdown or HTML document to an issue with 'gx artifacts create';
csv, pdf, Office files and the other types still need GitHub's web UI.

An asset follows the repository's visibility (on a private repository it is only
visible to people with access) and lives only while an issue or comment body
references its URL: an upload that is never referenced is an orphan.`,
}

var attachmentsUploadCmd = &cobra.Command{
	Use:   "upload <file>...",
	Short: "Upload images and videos and print their URL and Markdown",
	Long: `Upload one or more local images or videos against --owner/--repo and print, per
file, {file, url, markdown}. markdown is ![name](url) for an image and the bare URL
for a video (renders as a player on its own line).

Accepted: images (png gif jpg jpeg svg bmp tif tiff) up to 10 MB and videos (mp4 mov
webm) up to 100 MB (10 MB on free plans, enforced by GitHub). Anything else exits 3
before uploading: tested on 17 Dec 2026, this endpoint answers 422 for the other types
on GitHub's "Attaching files" page, whatever content type is sent. Markdown and HTML
documents can be attached to an issue with 'gx artifacts create'; the rest (csv, pdf,
docx, xlsx, zip, …) only in the GitHub web UI.

The uploads are orphans until a body references them; prefer --attach or
--upload-local-images on issues create/edit and comments add/edit.

Examples:
  gx attachments upload chart.png demo.mp4
  gx attachments upload chart.png --jq '#.markdown'
  gx attachments upload chart.png --dry-run`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		assets, err := attach.InspectAll(args)
		if err != nil {
			return validationError(err)
		}
		c, err := getClient()
		if err != nil {
			return err
		}
		urls, err := uploadAssets(c, assets)
		if err != nil {
			return err
		}
		rows := make([]map[string]any, 0, len(assets))
		for _, a := range assets {
			rows = append(rows, map[string]any{
				"file":     a.Path,
				"url":      urls[a.Abs],
				"markdown": a.Markdown(urls[a.Abs]),
			})
		}
		out, _ := json.Marshal(rows)
		return printData("attachments.upload", out)
	},
}

// validationError turns a client-side attachment check into an exit-3 error.
func validationError(err error) error {
	var ae *attach.Error
	if errors.As(err, &ae) {
		return &client.APIError{Kind: "validation", Detail: err.Error()}
	}
	return err
}

// uploadAssets resolves the repository id and uploads each asset once,
// returning asset URLs keyed by absolute path. Under --dry-run it lists the
// intended uploads (file, size, type, repository) and stops with ErrDryRun.
// If an upload fails, the ones already done are reported (they are orphans).
func uploadAssets(c *client.Client, assets []attach.Asset) (map[string]string, error) {
	ctx := context.Background()
	urls := map[string]string{}
	if len(assets) == 0 {
		return urls, nil
	}
	repoID, err := c.RepositoryID(ctx)
	if err != nil {
		return nil, err
	}
	if c.DryRun() {
		fmt.Fprintf(os.Stderr, "--dry-run: would upload %d file(s) to %s/%s (repository id %d) via POST %s, nothing sent:\n",
			len(assets), c.Owner(), c.Repo(), repoID, client.UploadsEndpoint())
		for _, a := range assets {
			fmt.Fprintf(os.Stderr, "  %s  %d bytes  %s\n", a.Path, a.Size, a.MIME)
		}
		return nil, client.ErrDryRun
	}
	var done []string
	for _, a := range assets {
		data, err := os.ReadFile(a.Abs)
		if err != nil {
			reportOrphans(done)
			return nil, fmt.Errorf("read %s: %w", a.Path, err)
		}
		if int64(len(data)) > a.Kind.Limit() {
			reportOrphans(done)
			return nil, &client.APIError{Kind: "validation", Detail: fmt.Sprintf("%s grew past GitHub's %s size limit after it was checked", a.Path, a.Kind)}
		}
		u, err := c.UploadAttachment(ctx, repoID, a.Name, a.MIME, data)
		if err != nil {
			reportOrphans(done)
			return nil, err
		}
		urls[a.Abs] = u
		done = append(done, fmt.Sprintf("%s → %s", a.Path, u))
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "uploaded %s → %s\n", a.Path, u)
		}
	}
	return urls, nil
}

func reportOrphans(done []string) {
	if len(done) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "note: %d file(s) were uploaded before the failure and are orphans unless a body references them:\n", len(done))
	for _, d := range done {
		fmt.Fprintf(os.Stderr, "  %s\n", d)
	}
}

// attachPlan is the validated, not yet uploaded, set of attachments for one
// body: local image references to rewrite and --attach files to append.
type attachPlan struct {
	assets   []attach.Asset // distinct files, body references first
	refs     []attach.Ref
	appended []attach.Asset // --attach files not already referenced in the body
	uploaded []string
}

// planAttachments validates everything locally (no network). It returns nil
// when neither --attach nor --upload-local-images was given. bodyGiven says
// whether the command received a body (--body / --body-file / --file);
// --upload-local-images needs one. baseDir is where relative image paths
// resolve: the body file's directory, or the working directory for --body.
func planAttachments(body, baseDir string, bodyGiven bool) (*attachPlan, error) {
	if len(attachFiles) == 0 && !uploadLocalImages {
		return nil, nil
	}
	p := &attachPlan{}
	seen := map[string]bool{}
	if uploadLocalImages {
		if !bodyGiven {
			return nil, &client.APIError{Kind: "validation", Detail: "--upload-local-images needs a body (--body or a body file) to scan"}
		}
		refs, skipped := attach.FindLocalImages(body, baseDir)
		for _, s := range skipped {
			fmt.Fprintf(os.Stderr, "warning: --upload-local-images: %s: %s, left unchanged\n", s.Target, s.Reason)
		}
		for _, r := range refs {
			if seen[r.Abs] {
				p.refs = append(p.refs, r)
				continue
			}
			// The body, not the command line, names these files. Inspect
			// accepts only images and videos (by name, before reading a
			// byte), so a body from elsewhere cannot make gx upload a config
			// or data file (e.g. a .json or .yml holding credentials).
			a, err := attach.Inspect(r.Abs)
			if err != nil {
				return nil, validationError(fmt.Errorf("body image %s: %w", r.Target, err))
			}
			a.Path = r.Target
			seen[r.Abs] = true
			p.refs = append(p.refs, r)
			p.assets = append(p.assets, a)
		}
	}
	files, err := attach.InspectAll(attachFiles)
	if err != nil {
		return nil, validationError(err)
	}
	for _, a := range files {
		if seen[a.Abs] {
			continue // already referenced in the body: rewritten in place, not appended
		}
		seen[a.Abs] = true
		p.assets = append(p.assets, a)
		p.appended = append(p.appended, a)
	}
	return p, nil
}

// apply uploads the plan's files (each once) and returns body with local
// references replaced by their URLs and one Markdown line per --attach file
// appended. Under --dry-run it returns ErrDryRun after listing the uploads.
func (p *attachPlan) apply(c *client.Client, body string) (string, error) {
	if p == nil {
		return body, nil
	}
	urls, err := uploadAssets(c, p.assets)
	if err != nil {
		if errors.Is(err, client.ErrDryRun) {
			fmt.Fprintln(os.Stderr, "note: only the uploads are shown; the command then sends the body, and may send more")
		}
		return "", err
	}
	for _, a := range p.assets {
		p.uploaded = append(p.uploaded, fmt.Sprintf("%s → %s", a.Path, urls[a.Abs]))
	}
	kinds := map[string]attach.Kind{}
	for _, a := range p.assets {
		kinds[a.Abs] = a.Kind
	}
	body = attach.Rewrite(body, p.refs, urls, kinds)
	lines := make([]string, 0, len(p.appended))
	for _, a := range p.appended {
		lines = append(lines, a.Markdown(urls[a.Abs]))
	}
	return attach.AppendBlock(body, lines), nil
}

// warnOrphans is called when the write that would reference the uploads
// fails: the assets exist but nothing points at them.
func (p *attachPlan) warnOrphans() {
	if p != nil {
		reportOrphans(p.uploaded)
	}
}

// bodyBaseDir is the directory relative image paths resolve against: the
// body file's directory, else the working directory.
func bodyBaseDir(bodyFile string) string {
	if bodyFile != "" {
		if abs, err := filepath.Abs(bodyFile); err == nil {
			return filepath.Dir(abs)
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}
