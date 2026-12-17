package ledger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// LedgerDir is the folder (relative to the repo root) that holds the ledger.
const LedgerDir = ".changes"

// Check is one command that proves a change works, such as tests or lint.
type Check struct {
	Name    string `yaml:"name"`
	Run     string `yaml:"run"`
	Timeout string `yaml:"timeout,omitempty"`
}

// Hooks are commands run after a change is submitted or landed.
// They get a JSON summary of the change on standard input.
type Hooks struct {
	OnSubmit string `yaml:"on_submit,omitempty"`
	OnLand   string `yaml:"on_land,omitempty"`
}

// Config is .changes/config.yaml.
type Config struct {
	BaseBranch   string  `yaml:"base_branch"`
	BranchPrefix string  `yaml:"branch_prefix"`
	WorktreeDir  string  `yaml:"worktree_dir"`
	Checks       []Check `yaml:"checks"`
	Hooks        Hooks   `yaml:"hooks"`
}

func (c Check) timeout() time.Duration {
	if c.Timeout == "" {
		return 10 * time.Minute
	}
	d, err := time.ParseDuration(c.Timeout)
	if err != nil || d <= 0 {
		return 10 * time.Minute
	}
	return d
}

func defaultConfigText(baseBranch, repoName string) string {
	return fmt.Sprintf(`# Markline settings. Plain YAML; edit by hand.
#
# base_branch: the branch changes are landed into.
# branch_prefix: every change gets its own branch named <prefix><id>-<slug>.
# worktree_dir: where change worktrees are created, relative to the repo root.
base_branch: %s
branch_prefix: chg/
worktree_dir: ../%s-worktrees

# Checks prove a change works. Markline runs them with `+"`markline verify`"+`,
# but only after a person approves each exact command with
# `+"`markline trust approve`"+`. Editing a command un-approves it.
# Example:
# checks:
#   - name: test
#     run: go test ./...
#     timeout: 10m
#   - name: vet
#     run: go vet ./...
checks: []

# Hooks run after submit or land and get a JSON summary on standard input.
# Use them to hand a change off to Obsidian or Aletheia. They need approval too.
# Example:
# hooks:
#   on_land: powershell -NoProfile -File scripts/to-obsidian.ps1
hooks: {}
`, baseBranch, repoName)
}

// LoadConfig reads .changes/config.yaml from the repo root.
func LoadConfig(root string) (*Config, error) {
	path := filepath.Join(root, LedgerDir, "config.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no ledger here yet: run `markline init` in %s", root)
		}
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s is not valid YAML: %w", path, err)
	}
	if c.BaseBranch == "" {
		c.BaseBranch = "main"
	}
	if c.BranchPrefix == "" {
		c.BranchPrefix = "chg/"
	}
	if c.WorktreeDir == "" {
		c.WorktreeDir = "../" + filepath.Base(root) + "-worktrees"
	}
	seen := map[string]bool{}
	for i, ch := range c.Checks {
		if strings.TrimSpace(ch.Name) == "" || strings.TrimSpace(ch.Run) == "" {
			return nil, fmt.Errorf("check #%d in config.yaml needs both a name and a run command", i+1)
		}
		if seen[ch.Name] {
			return nil, fmt.Errorf("two checks are named %q in config.yaml; names must be unique", ch.Name)
		}
		seen[ch.Name] = true
	}
	return &c, nil
}
