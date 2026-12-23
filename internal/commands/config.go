package commands

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/nicolasacchi/gx/internal/client"
	"github.com/nicolasacchi/gx/internal/config"
	"github.com/spf13/cobra"
)

var (
	configOwner string
	configRepo  string
)

func init() {
	rootCmd.AddCommand(configCmd)
	configCmd.AddCommand(configAddCmd)
	configCmd.AddCommand(configRemoveCmd)
	configCmd.AddCommand(configListCmd)
	configCmd.AddCommand(configUseCmd)
	configCmd.AddCommand(configCurrentCmd)

	configAddCmd.Flags().StringVar(&configOwner, "owner", "", "GitHub org/user (required)")
	configAddCmd.Flags().StringVar(&configRepo, "repo", "", "Repository name (required)")
	_ = configAddCmd.MarkFlagRequired("owner")
	_ = configAddCmd.MarkFlagRequired("repo")
}

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage gx configuration",
}

var configAddCmd = &cobra.Command{
	Use:   "add <name>",
	Short: "Add a named project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if dryRun() {
			return dryRunConfigWrite(fmt.Sprintf("save project %q (%s/%s)", args[0], configOwner, configRepo))
		}
		if err := config.AddProject(args[0], configOwner, configRepo); err != nil {
			return err
		}
		if !quietFlag {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Project %q saved\n", args[0])
		}
		return nil
	},
}

var configRemoveCmd = &cobra.Command{
	Use:   "remove <name>",
	Short: "Remove a named project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if dryRun() {
			if err := requireConfiguredProject(args[0]); err != nil {
				return err
			}
			return dryRunConfigWrite(fmt.Sprintf("remove project %q", args[0]))
		}
		return config.RemoveProject(args[0])
	},
}

var configListCmd = &cobra.Command{
	Use:   "list",
	Short: "List configured projects",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.ListProjects()
		if err != nil {
			return fmt.Errorf("no config file; run 'gx config add' first")
		}
		var rows []map[string]any
		for name, p := range cfg.Projects {
			isDefault := "no"
			if name == cfg.DefaultProject {
				isDefault = "yes"
			}
			rows = append(rows, map[string]any{
				"name":    name,
				"owner":   p.Owner,
				"repo":    p.Repo,
				"default": isDefault,
			})
		}
		data, _ := json.Marshal(rows)
		return printData("config.list", data)
	},
}

var configUseCmd = &cobra.Command{
	Use:   "use <name>",
	Short: "Set default project",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if dryRun() {
			if err := requireConfiguredProject(args[0]); err != nil {
				return err
			}
			return dryRunConfigWrite(fmt.Sprintf("set default project to %q", args[0]))
		}
		return config.SetDefaultProject(args[0])
	},
}

var configCurrentCmd = &cobra.Command{
	Use:   "current",
	Short: "Show current default project",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.ListProjects()
		if err != nil {
			return fmt.Errorf("no config file")
		}
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), cfg.DefaultProject)
		return nil
	},
}

// dryRunConfigWrite stops a local config write under --dry-run the same way the
// client stops a GitHub write: it prints the intended change and returns
// client.ErrDryRun, which Execute turns into exit 0. The config file is the
// only thing gx writes locally, so without this `gx --dry-run config add` used
// to rewrite it.
func dryRunConfigWrite(change string) error {
	path, err := config.FilePath()
	if err != nil {
		path = "~/.config/gx/config.toml"
	}
	fmt.Fprintf(os.Stderr, "--dry-run: would %s in %s\n", change, path)
	return client.ErrDryRun
}

// requireConfiguredProject mirrors the validation RemoveProject and
// SetDefaultProject do, so a dry run reports the same error a real run would.
func requireConfiguredProject(name string) error {
	cfg, err := config.ListProjects()
	if err != nil {
		return fmt.Errorf("no config file found")
	}
	if _, ok := cfg.Projects[name]; !ok {
		return fmt.Errorf("project %q not found", name)
	}
	return nil
}
