package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A config file that does not parse must survive every config command, and the
// message must not say that there is no file.
func TestConfigCommandsKeepABrokenFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config", "gx", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	broken := "[projects.old]\nowner = \"acme\"\nrepo = \"webapp\nx = 1\n"
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"config", "add", "new", "--owner", "acme", "--repo", "shop"},
		{"config", "remove", "old"},
		{"config", "use", "old"},
		{"config", "use", "old", "--dry-run"},
		{"config", "list"},
		{"config", "current"},
	} {
		_, err := runGx(t, args...)
		if err == nil || !strings.Contains(err.Error(), "toml") {
			t.Errorf("%v: want the parse error, got %v", args, err)
		}
		if b, _ := os.ReadFile(path); string(b) != broken {
			t.Fatalf("%v changed the file:\n%s", args, b)
		}
	}
}

func TestConfigWithoutAFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := runGx(t, "config", "use", "old"); err == nil || !strings.Contains(err.Error(), "no config file") {
		t.Errorf("use without a file: %v", err)
	}
	if _, err := runGx(t, "config", "add", "new", "--owner", "acme", "--repo", "shop"); err != nil {
		t.Fatalf("add without a file: %v", err)
	}
	if out, err := runGx(t, "config", "list", "--json"); err != nil || !strings.Contains(out, "shop") {
		t.Errorf("list after add: %v %s", err, out)
	}
}
