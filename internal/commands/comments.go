package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var (
	commentBody     string
	commentBodyFile string
)

func init() {
	rootCmd.AddCommand(commentsCmd)
	commentsCmd.AddCommand(commentsListCmd)
	commentsCmd.AddCommand(commentsAddCmd)
	commentsCmd.AddCommand(commentsEditCmd)
	commentsCmd.AddCommand(commentsDeleteCmd)

	commentsAddCmd.Flags().StringVar(&commentBody, "body", "", "Comment body")
	commentsAddCmd.Flags().StringVar(&commentBodyFile, "file", "", "Read body from file")

	commentsEditCmd.Flags().StringVar(&commentBody, "body", "", "New comment body")
	commentsEditCmd.Flags().StringVar(&commentBodyFile, "file", "", "Read new body from file")
}

var commentsCmd = &cobra.Command{
	Use:   "comments",
	Short: "Manage issue comments",
}

var commentsListCmd = &cobra.Command{
	Use:   "list <issue-number>",
	Short: "List comments on an issue",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		comments, more, err := listPages(c, "issues/"+args[0]+"/comments", nil, limitFlag)
		if err != nil {
			return err
		}
		note := moreNote(more, limitFlag)
		if more {
			note += "; oldest first, so the newest are missing"
		}
		fmt.Fprintf(os.Stderr, "comments: %d%s\n", len(comments), note)

		var rows []map[string]any
		for _, raw := range comments {
			var cm struct {
				ID        int                    `json:"id"`
				User      struct{ Login string } `json:"user"`
				Body      string                 `json:"body"`
				CreatedAt string                 `json:"created_at"`
			}
			_ = json.Unmarshal(raw, &cm)
			body := cm.Body
			if len(body) > 200 {
				body = body[:197] + "..."
			}
			rows = append(rows, map[string]any{
				"id":         cm.ID,
				"user":       cm.User.Login,
				"body":       body,
				"created_at": cm.CreatedAt,
			})
		}
		if rows == nil {
			rows = []map[string]any{}
		}
		out, _ := json.Marshal(rows)
		return printData("comments.list", out)
	},
}

var commentsAddCmd = &cobra.Command{
	Use:   "add <issue-number>",
	Short: "Add a comment",
	Long: `Add a comment to an issue from --body or --file.

--attach uploads a local image or video (repeatable) and appends its Markdown; with --attach
the body may be omitted. --upload-local-images uploads the local images and videos referenced
as ![alt](path) in the body (relative to the --file directory, or to the working
directory for --body) and replaces the paths with their URLs.

Examples:
  gx comments add 123 --body "Orders by week" --attach chart.png
  gx comments add 123 --file update.md --upload-local-images`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}

		body := commentBody
		if commentBodyFile != "" {
			content, err := os.ReadFile(commentBodyFile)
			if err != nil {
				return err
			}
			body = string(content)
		}
		if body == "" && len(attachFiles) == 0 {
			return fmt.Errorf("provide --body, --file or --attach")
		}
		plan, err := planAttachments(body, bodyBaseDir(commentBodyFile), cmd.Flags().Changed("body") || commentBodyFile != "")
		if err != nil {
			return err
		}
		if body, err = plan.apply(c, body); err != nil {
			return err
		}

		data, err := c.Post(context.Background(), "issues/"+args[0]+"/comments", map[string]any{"body": body})
		if err != nil {
			plan.warnOrphans()
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "comment added on #%s\n", args[0])
		}
		return printData("", data)
	},
}

var commentsEditCmd = &cobra.Command{
	Use:   "edit <comment-id>",
	Short: "Edit a comment by its comment ID",
	Long: `Edit an issue comment. The <comment-id> is the numeric comment id
(from 'gx comments list'), not the issue number.

--attach (repeatable) appends uploaded files to the new body, or to the current
body when neither --body nor --file is given. --upload-local-images works as on
'comments add'.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		// With --attach, a blank body would replace the comment's text.
		if err := refuseEmptyFlags(cmd, "body", "file"); err != nil {
			return err
		}
		body := commentBody
		if commentBodyFile != "" {
			content, err := os.ReadFile(commentBodyFile)
			if err != nil {
				return err
			}
			body = string(content)
		}
		bodyGiven := cmd.Flags().Changed("body") || commentBodyFile != ""
		if bodyGiven && isBlank(body) {
			return invalidInput("the new body is empty: gx does not erase a comment's text")
		}
		if body == "" && len(attachFiles) == 0 {
			return fmt.Errorf("provide --body, --file or --attach")
		}
		plan, err := planAttachments(body, bodyBaseDir(commentBodyFile), bodyGiven)
		if err != nil {
			return err
		}
		if plan != nil && !bodyGiven {
			// --attach with no new body appends to the comment's current body.
			current, err := c.Get(context.Background(), "issues/comments/"+args[0], nil)
			if err != nil {
				return err
			}
			var cm struct {
				Body string `json:"body"`
			}
			if err := json.Unmarshal(current, &cm); err != nil {
				return fmt.Errorf("read the current body of comment %s: %w", args[0], err)
			}
			body = cm.Body
		}
		if body, err = plan.apply(c, body); err != nil {
			return err
		}
		data, err := c.Patch(context.Background(), "issues/comments/"+args[0], map[string]any{"body": body})
		if err != nil {
			plan.warnOrphans()
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "comment %s edited\n", args[0])
		}
		return printData("", data)
	},
}

var commentsDeleteCmd = &cobra.Command{
	Use:   "delete <comment-id>",
	Short: "Delete a comment by its comment ID",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := getClient()
		if err != nil {
			return err
		}
		// Deleting a comment is irreversible — gate it behind --yes/--dry-run.
		if dryRun() {
			fmt.Fprintf(os.Stderr, "--dry-run: would delete comment %s, no changes made\n", args[0])
			return nil
		}
		if err := requireConfirm(fmt.Sprintf("deleting comment %s", args[0])); err != nil {
			return err
		}
		if err := c.Delete(context.Background(), "issues/comments/"+args[0]); err != nil {
			return err
		}
		if !quietFlag {
			fmt.Fprintf(os.Stderr, "comment %s deleted\n", args[0])
		}
		return nil
	},
}
