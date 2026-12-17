package ledger

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	// Required checks always run, whatever profile a change picks.
	Required bool `yaml:"required,omitempty"`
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
	// Profiles are named sets of checks, e.g. quick: [test].
	Profiles       map[string][]string `yaml:"profiles,omitempty"`
	DefaultProfile string              `yaml:"default_profile,omitempty"`
	Hooks          Hooks               `yaml:"hooks"`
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

# Profiles are named sets of checks. A change picks one with
# `+"`markline start --profile quick`"+` or `+"`markline verify --profile quick`"+`.
# A check marked `+"`required: true`"+` runs whatever profile is picked.
# Without profiles, every check runs.
# Example:
# profiles:
#   quick: [test]
#   full: [test, vet]
# default_profile: full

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
	for name, list := range c.Profiles {
		if len(list) == 0 {
			return nil, fmt.Errorf("profile %q in config.yaml has no checks", name)
		}
		for _, n := range list {
			if !seen[n] {
				return nil, fmt.Errorf("profile %q in config.yaml names check %q, which isn't under checks:", name, n)
			}
		}
	}
	if c.DefaultProfile != "" && c.Profiles[c.DefaultProfile] == nil {
		return nil, fmt.Errorf("default_profile %q in config.yaml isn't under profiles:", c.DefaultProfile)
	}
	return &c, nil
}

// SelectChecks works out which checks a change runs. A list of names wins,
// then a profile, then default_profile, then every check. Required checks
// are always added. The result keeps the order of config.yaml.
func (c *Config) SelectChecks(profile string, only []string) ([]Check, error) {
	byName := map[string]bool{}
	for _, ch := range c.Checks {
		byName[ch.Name] = true
	}
	var names []string
	switch {
	case len(only) > 0:
		for _, n := range only {
			if !byName[n] {
				return nil, fmt.Errorf("there's no check named %q in config.yaml", n)
			}
		}
		names = only
	case profile != "":
		list, ok := c.Profiles[profile]
		if !ok {
			return nil, fmt.Errorf("there's no profile named %q in config.yaml%s", profile, c.profileHint())
		}
		names = list
	case c.DefaultProfile != "":
		names = c.Profiles[c.DefaultProfile]
	default:
		return append([]Check(nil), c.Checks...), nil
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	var out []Check
	for _, ch := range c.Checks {
		if want[ch.Name] || ch.Required {
			out = append(out, ch)
		}
	}
	return out, nil
}

func (c *Config) profileHint() string {
	if len(c.Profiles) == 0 {
		return " (no profiles are set up)"
	}
	var names []string
	for n := range c.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return " (profiles: " + strings.Join(names, ", ") + ")"
}
