package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
	cliconfig "github.com/nicolasacchi/clicore/config"
)

type Project struct {
	Token string `toml:"token,omitempty"`
	Owner string `toml:"owner"`
	Repo  string `toml:"repo"`
}

type Config struct {
	DefaultProject string              `toml:"default_project,omitempty"`
	Projects       map[string]*Project `toml:"projects,omitempty"`
}

type Credentials struct {
	Token string
	Owner string
	Repo  string
}

func configFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "gx", "config.toml"), nil
}

// FilePath returns the path of the gx config file (~/.config/gx/config.toml).
func FilePath() (string, error) { return configFilePath() }

func loadConfigFile() (*Config, error) {
	path, err := configFilePath()
	if err != nil {
		return nil, err
	}
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, cliconfig.SafeParseError(err))
	}
	return &cfg, nil
}

func saveConfigFile(cfg *Config) error {
	path, err := configFilePath()
	if err != nil {
		return err
	}
	// Atomic temp+rename (clicore) — replaces the O_TRUNC write so an
	// interrupted encode can't corrupt a config that already holds credentials.
	return cliconfig.SaveTOML(path, cfg)
}

func resolveProject(cfg *Config, projectFlag string) *Project {
	if cfg == nil {
		return nil
	}
	if projectFlag != "" && cfg.Projects != nil {
		if p, ok := cfg.Projects[projectFlag]; ok {
			return p
		}
		return nil
	}
	if cfg.DefaultProject != "" && cfg.Projects != nil {
		if p, ok := cfg.Projects[cfg.DefaultProject]; ok {
			return p
		}
	}
	return nil
}

// projectFor returns the project to read credentials from, nil when there is
// none. A file that is there but cannot be read is an error, and so is a
// --project that is not in it: falling back to the environment would use the
// credentials of another account without a word.
func projectFor(projectFlag string) (*Project, error) {
	cfg, err := loadConfigFile()
	if err != nil {
		_, pathErr := configFilePath()
		if pathErr == nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return nil, err
		}
		if projectFlag != "" {
			return nil, fmt.Errorf("project %q not found: there is no config file", projectFlag)
		}
		return nil, nil
	}
	p := resolveProject(cfg, projectFlag)
	if p == nil && projectFlag != "" {
		return nil, fmt.Errorf("project %q not found in the config file ('gx config list' shows the names)", projectFlag)
	}
	return p, nil
}

// ghAuthToken reads the token from gh CLI.
func ghAuthToken() string {
	cmd := exec.Command("gh", "auth", "token")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// LoadCredentials resolves credentials: flag > env > gh auth > config file.
func LoadCredentials(tokenFlag, ownerFlag, repoFlag, projectFlag string) (*Credentials, error) {
	creds := &Credentials{}

	// Config file for defaults
	p, err := projectFor(projectFlag)
	if err != nil {
		return nil, err
	}
	if p != nil {
		creds.Token = p.Token
		creds.Owner = p.Owner
		creds.Repo = p.Repo
	}

	// gh auth token (fallback)
	if creds.Token == "" {
		creds.Token = ghAuthToken()
	}

	// Env vars override config
	if v := os.Getenv("GITHUB_TOKEN"); v != "" {
		creds.Token = v
	}
	if v := os.Getenv("GX_OWNER"); v != "" {
		creds.Owner = v
	}
	if v := os.Getenv("GX_REPO"); v != "" {
		creds.Repo = v
	}

	// Flags override everything
	if tokenFlag != "" {
		creds.Token = tokenFlag
	}
	if ownerFlag != "" {
		creds.Owner = ownerFlag
	}
	if repoFlag != "" {
		creds.Repo = repoFlag
	}

	if creds.Token == "" {
		return nil, fmt.Errorf("token required: use --token flag, GITHUB_TOKEN env var, gh auth login, or 'gx config add'")
	}
	if creds.Owner == "" {
		return nil, fmt.Errorf("owner required: use --owner flag, GX_OWNER env var, or 'gx config add'")
	}
	if creds.Repo == "" {
		return nil, fmt.Errorf("repo required: use --repo flag, GX_REPO env var, or 'gx config add'")
	}

	return creds, nil
}

func AddProject(name, owner, repo string) error {
	cfg, err := loadConfigFile()
	if errors.Is(err, os.ErrNotExist) {
		cfg = &Config{}
	} else if err != nil {
		// Saving over a file that does not parse would erase every project in it.
		return err
	}
	if cfg.Projects == nil {
		cfg.Projects = make(map[string]*Project)
	}
	cfg.Projects[name] = &Project{Owner: owner, Repo: repo}
	if cfg.DefaultProject == "" {
		cfg.DefaultProject = name
	}
	return saveConfigFile(cfg)
}

func RemoveProject(name string) error {
	cfg, err := ListProjects()
	if err != nil {
		return err
	}
	if _, ok := cfg.Projects[name]; !ok {
		return fmt.Errorf("project %q not found", name)
	}
	delete(cfg.Projects, name)
	if cfg.DefaultProject == name {
		cfg.DefaultProject = ""
		for k := range cfg.Projects {
			cfg.DefaultProject = k
			break
		}
	}
	return saveConfigFile(cfg)
}

func SetDefaultProject(name string) error {
	cfg, err := ListProjects()
	if err != nil {
		return err
	}
	if _, ok := cfg.Projects[name]; !ok {
		return fmt.Errorf("project %q not found", name)
	}
	cfg.DefaultProject = name
	return saveConfigFile(cfg)
}

// ListProjects reads the config file. It fails when there is no file and when
// the file does not parse, with a message that tells the two apart.
func ListProjects() (*Config, error) {
	cfg, err := loadConfigFile()
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no config file found; run 'gx config add' first")
	}
	return cfg, err
}

func MaskToken(token string) string {
	if len(token) <= 10 {
		return "***"
	}
	return token[:8] + "***" + token[len(token)-4:]
}
