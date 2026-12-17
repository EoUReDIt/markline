package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Status values a change moves through.
const (
	StatusActive    = "active"
	StatusVerified  = "verified"
	StatusSubmitted = "submitted"
	StatusLanded    = "landed"
	StatusAbandoned = "abandoned"
)

// CheckResult is the recorded outcome of one trusted check.
type CheckResult struct {
	Name          string `yaml:"name" json:"name"`
	CommandSHA256 string `yaml:"command_sha256" json:"command_sha256"`
	ExitCode      int    `yaml:"exit_code" json:"exit_code"`
	Passed        bool   `yaml:"passed" json:"passed"`
	RanAt         string `yaml:"ran_at" json:"ran_at"`
	DurationMS    int64  `yaml:"duration_ms" json:"duration_ms"`
}

// Entry is one change record: YAML frontmatter plus a Markdown body.
// Markline writes the frontmatter; people and agents should not edit it by hand.
type Entry struct {
	ID           string        `yaml:"id" json:"id"`
	Title        string        `yaml:"title" json:"title"`
	Status       string        `yaml:"status" json:"status"`
	Actor        string        `yaml:"actor" json:"actor"`
	Branch       string        `yaml:"branch,omitempty" json:"branch,omitempty"`
	BaseBranch   string        `yaml:"base_branch" json:"base_branch"`
	Worktree     string        `yaml:"worktree,omitempty" json:"worktree,omitempty"`
	BaseSHA      string        `yaml:"base_sha" json:"base_sha"`
	HeadSHA      string        `yaml:"head_sha" json:"head_sha"`
	FilesTouched []string      `yaml:"files_touched" json:"files_touched"`
	Insertions   int           `yaml:"insertions" json:"insertions"`
	Deletions    int           `yaml:"deletions" json:"deletions"`
	Profile      string        `yaml:"profile,omitempty" json:"profile,omitempty"`
	OnlyChecks   []string      `yaml:"only_checks,omitempty" json:"only_checks,omitempty"`
	Checks       []CheckResult `yaml:"checks" json:"checks"`
	VerifiedHash string        `yaml:"verified_fingerprint,omitempty" json:"verified_fingerprint,omitempty"`
	LandedSHA    string        `yaml:"landed_sha,omitempty" json:"landed_sha,omitempty"`
	MemoryRefs   []string      `yaml:"memory_refs" json:"memory_refs"`
	Created      string        `yaml:"created" json:"created"`
	Updated      string        `yaml:"updated" json:"updated"`

	// Body is the Markdown below the frontmatter. Not part of the YAML.
	Body string `yaml:"-" json:"-"`
	// Path is the file the entry was read from, relative to the repo root.
	Path string `yaml:"-" json:"path,omitempty"`
}

// Markers around the parts of the body that Markline rewrites.
const (
	diffStart   = "<!-- markline:diff:start -->"
	diffEnd     = "<!-- markline:diff:end -->"
	checksStart = "<!-- markline:checks:start -->"
	checksEnd   = "<!-- markline:checks:end -->"
	commitStart = "<!-- markline:commits:start -->"
	commitEnd   = "<!-- markline:commits:end -->"
)

var idPattern = regexp.MustCompile(`^CHG-(\d{3,})$`)

// ParseEntry reads an entry file's text.
func ParseEntry(data []byte) (*Entry, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errors.New("missing frontmatter: the file must start with a line containing only ---")
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			end = len(rest) - 4
		} else {
			return nil, errors.New("frontmatter is not closed: add a line containing only ---")
		}
	}
	var e Entry
	if err := yaml.Unmarshal([]byte(rest[:end]), &e); err != nil {
		return nil, fmt.Errorf("frontmatter is not valid YAML: %w", err)
	}
	if !idPattern.MatchString(e.ID) {
		return nil, fmt.Errorf("frontmatter id %q is not like CHG-001", e.ID)
	}
	body := ""
	if end+5 <= len(rest) {
		body = rest[end+5:]
	}
	e.Body = strings.TrimLeft(body, "\n")
	return &e, nil
}

// Render turns an entry back into file text.
func (e *Entry) Render() ([]byte, error) {
	if e.FilesTouched == nil {
		e.FilesTouched = []string{}
	}
	if e.Checks == nil {
		e.Checks = []CheckResult{}
	}
	if e.MemoryRefs == nil {
		e.MemoryRefs = []string{}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(e); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString("---\n")
	out.Write(buf.Bytes())
	out.WriteString("---\n\n")
	out.WriteString(strings.TrimLeft(e.Body, "\n"))
	if !strings.HasSuffix(e.Body, "\n") {
		out.WriteString("\n")
	}
	return out.Bytes(), nil
}

// IDNumber returns the number part of an id like CHG-012.
func IDNumber(id string) int {
	m := idPattern.FindStringSubmatch(id)
	if m == nil {
		return 0
	}
	n := 0
	fmt.Sscanf(m[1], "%d", &n)
	return n
}

// FormatID turns 12 into CHG-012.
func FormatID(n int) string { return fmt.Sprintf("CHG-%03d", n) }

// NormalizeID accepts "12", "012", "chg-12" or "CHG-012" and returns CHG-012.
func NormalizeID(s string) (string, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	s = strings.TrimPrefix(s, "CHG-")
	n := 0
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil || n <= 0 || fmt.Sprint(n) != strings.TrimLeft(s, "0") {
		return "", fmt.Errorf("%q is not a change id (expected something like CHG-001 or 1)", s)
	}
	return FormatID(n), nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug makes a short file-name friendly version of a title.
func Slug(title string) string {
	s := nonSlug.ReplaceAllString(strings.ToLower(title), "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s == "" {
		s = "change"
	}
	return s
}

// newBody builds the starting Markdown body for a change.
func newBody(id, title, intent string) string {
	if strings.TrimSpace(intent) == "" {
		intent = "_What is this change for? Write it here._"
	}
	return fmt.Sprintf(`# %s: %s

## Intent

%s

## Diff summary

%s
_Not synced yet. Run `+"`markline sync`"+`._
%s

## Commits

%s
_No commits yet._
%s

## Verification

%s
_No checks run yet. Run `+"`markline verify`"+`._
%s

## Notes

`, id, title, strings.TrimSpace(intent), diffStart, diffEnd, commitStart, commitEnd, checksStart, checksEnd)
}

// replaceBlock swaps the text between two markers. If the markers are
// missing (someone deleted them), the block is added at the end instead.
func replaceBlock(body, start, end, content, heading string) string {
	i := strings.Index(body, start)
	j := strings.Index(body, end)
	block := start + "\n" + strings.TrimRight(content, "\n") + "\n" + end
	if i < 0 || j < 0 || j < i {
		return strings.TrimRight(body, "\n") + "\n\n## " + heading + "\n\n" + block + "\n"
	}
	return body[:i] + block + body[j+len(end):]
}

// replaceBlockBefore is replaceBlock, except that a missing block is added
// just before the "## before" heading (if there is one), so entries made by
// older versions get the new section in a sensible place.
func replaceBlockBefore(body, start, end, content, heading, before string) string {
	if strings.Contains(body, start) && strings.Contains(body, end) {
		return replaceBlock(body, start, end, content, heading)
	}
	k := strings.Index(body, "\n## "+before+"\n")
	if k < 0 {
		return replaceBlock(body, start, end, content, heading)
	}
	block := "\n## " + heading + "\n\n" + start + "\n" + strings.TrimRight(content, "\n") + "\n" + end + "\n"
	return body[:k] + block + body[k:]
}
