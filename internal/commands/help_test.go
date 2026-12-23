package commands

import (
	"strings"
	"testing"
)

// Subcommand pages name every global flag in a few lines; the root page has the
// descriptions.
func TestHelp_GlobalFlags(t *testing.T) {
	issuesList, _, err := rootCmd.Find([]string{"issues", "list"})
	if err != nil {
		t.Fatal(err)
	}
	_, got, ok := strings.Cut(issuesList.UsageString(), "\nGlobal Flags:\n")
	if !ok {
		t.Fatal("no Global Flags block")
	}
	want := `  --dry-run, --jq <gjson, not jq>, --json, --limit N (50), --owner <string>,
  --project <name in config.toml, not a board>, -q/--quiet, --repo <name, without the owner>,
  -v/--verbose, --yes (=--confirm); credentials (--token) and details: gx --help
`
	if got != want {
		t.Errorf("global block:\n%s\nwant:\n%s", got, want)
	}

	if root := rootCmd.UsageString(); !strings.Contains(root, "Repository name (overrides GX_REPO)") {
		t.Errorf("root help lost the descriptions:\n%s", root)
	}
}
