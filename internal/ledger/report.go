package ledger

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// AgentContext is a compact summary of one change for an AI agent
// (the "context packager" idea carried over from Git Clerk).
type AgentContext struct {
	ID           string        `json:"id"`
	Title        string        `json:"title"`
	Status       string        `json:"status"`
	Actor        string        `json:"actor"`
	Branch       string        `json:"branch"`
	BaseBranch   string        `json:"base_branch"`
	WorkIn       string        `json:"work_in"`
	FilesTouched []string      `json:"files_touched"`
	Insertions   int           `json:"insertions"`
	Deletions    int           `json:"deletions"`
	Checks       []CheckResult `json:"checks"`
	CheckPlan    []string      `json:"check_plan"`
	MemoryRefs   []string      `json:"memory_refs"`
	Intent       string        `json:"intent"`
	NextStep     string        `json:"next_step"`
	Rules        []string      `json:"rules"`
	EntryPath    string        `json:"entry_path"`
}

var agentRules = []string{
	"Edit code only inside work_in.",
	"Do not edit files under .changes/ by hand; Markline writes them.",
	"Run `markline sync <id>` after edits and `markline verify <id>` before submitting.",
	"Run `markline submit <id>` when checks pass. Only a person can land a change or approve commands.",
	"To explain a commit in the ledger, end its message with a line like `Markline-Note: why you did it`, or use `markline save \"what\" --note \"why\"`.",
}

// Context builds the agent summary for a change.
func (l *Ledger) Context(id string) (*AgentContext, error) {
	e, err := l.Get(id)
	if err != nil {
		return nil, err
	}
	plan, err := l.CheckPlan(e)
	if err != nil {
		plan = []string{}
	}
	return &AgentContext{
		ID: e.ID, Title: e.Title, Status: e.Status, Actor: e.Actor,
		Branch: e.Branch, BaseBranch: e.BaseBranch, WorkIn: l.worktreeAbs(e),
		FilesTouched: nonNil(e.FilesTouched), Insertions: e.Insertions, Deletions: e.Deletions,
		Checks: e.Checks, CheckPlan: plan, MemoryRefs: nonNil(e.MemoryRefs), Intent: section(e.Body, "Intent"),
		NextStep: NextStep(e), Rules: agentRules, EntryPath: e.Path,
	}, nil
}

// Markdown renders the agent summary as short Markdown.
func (c *AgentContext) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n", c.ID, c.Title)
	fmt.Fprintf(&b, "- Status: %s (next: %s)\n", c.Status, c.NextStep)
	fmt.Fprintf(&b, "- Branch: `%s` (lands into `%s`)\n", c.Branch, c.BaseBranch)
	fmt.Fprintf(&b, "- Work in: `%s`\n", c.WorkIn)
	fmt.Fprintf(&b, "- Entry: `%s`\n", c.EntryPath)
	if len(c.CheckPlan) > 0 {
		fmt.Fprintf(&b, "- Checks that verify runs: %s\n", strings.Join(c.CheckPlan, ", "))
	}
	if len(c.MemoryRefs) > 0 {
		fmt.Fprintf(&b, "- Memory: %s\n", strings.Join(c.MemoryRefs, ", "))
	}
	if c.Intent != "" {
		fmt.Fprintf(&b, "\n## Intent\n\n%s\n", c.Intent)
	}
	fmt.Fprintf(&b, "\n## Files touched (+%d / -%d)\n\n", c.Insertions, c.Deletions)
	if len(c.FilesTouched) == 0 {
		b.WriteString("None yet.\n")
	}
	for _, f := range c.FilesTouched {
		fmt.Fprintf(&b, "- `%s`\n", f)
	}
	if len(c.Checks) > 0 {
		b.WriteString("\n## Last checks\n\n")
		for _, ch := range c.Checks {
			mark := "pass"
			if !ch.Passed {
				mark = "FAIL"
			}
			fmt.Fprintf(&b, "- %s: %s (exit %d)\n", ch.Name, mark, ch.ExitCode)
		}
	}
	b.WriteString("\n## Rules\n\n")
	for _, r := range c.Rules {
		fmt.Fprintf(&b, "- %s\n", r)
	}
	return b.String()
}

// NextStep says in plain words what should happen next for a change.
func NextStep(e *Entry) string {
	switch e.Status {
	case StatusActive:
		if len(e.Checks) > 0 {
			return "fix the failing checks, then `markline verify " + e.ID + "`"
		}
		return "make the change, then `markline verify " + e.ID + "`"
	case StatusVerified:
		return "`markline submit " + e.ID + "`, or a person runs `markline land " + e.ID + "`"
	case StatusSubmitted:
		return "a person reviews and runs `markline land " + e.ID + "`"
	case StatusLanded:
		return "nothing, it's done"
	case StatusAbandoned:
		return "nothing, it was abandoned"
	}
	return "unknown status; run `markline doctor`"
}

// Section returns the text under a "## heading" in an entry body.
func Section(body, heading string) string { return section(body, heading) }

func section(body, heading string) string {
	marker := "## " + heading + "\n"
	i := strings.Index(body, marker)
	if i < 0 {
		return ""
	}
	rest := body[i+len(marker):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// WriteMap regenerates .changes/MAP.md from landed changes.
// It is fully derived from the entries, so it is safe to delete.
func (l *Ledger) WriteMap() error {
	entries, err := l.Entries()
	if err != nil {
		return err
	}
	type row struct {
		dir   string
		last  string
		count int
	}
	rows := map[string]*row{}
	for _, e := range entries {
		if e.Status != StatusLanded {
			continue
		}
		dirs := map[string]bool{}
		for _, f := range e.FilesTouched {
			d := path.Dir(filepath.ToSlash(f))
			if d == "." {
				d = "(repo root)"
			}
			dirs[d] = true
		}
		for d := range dirs {
			r := rows[d]
			if r == nil {
				r = &row{dir: d}
				rows[d] = r
			}
			r.count++
			r.last = e.ID // entries are sorted, so the last one wins
		}
	}
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Change map\n\nGenerated by Markline from landed changes. Don't edit; it is rewritten on every land.\n\n")
	if len(keys) == 0 {
		b.WriteString("No landed changes yet.\n")
	} else {
		b.WriteString("| Folder | Last change | Changes |\n| --- | --- | ---: |\n")
		for _, k := range keys {
			r := rows[k]
			fmt.Fprintf(&b, "| `%s` | %s | %d |\n", r.dir, r.last, r.count)
		}
	}
	return writeFileAtomic(l.dir("MAP.md"), []byte(b.String()))
}

// Problem is something `markline doctor` found.
type Problem struct {
	Severity string `json:"severity"` // "error" or "warning"
	Message  string `json:"message"`
	Fix      string `json:"fix"`
}

// Doctor looks for problems that happen after manual Git work, such as
// duplicate ids from merged branches or worktrees that were deleted by hand.
// It reports and suggests fixes; it does not change anything.
func (l *Ledger) Doctor() ([]Problem, error) {
	var probs []Problem
	files, err := filepath.Glob(l.dir("entries", "*.md"))
	if err != nil {
		return nil, err
	}
	ids := map[string][]string{}
	var entries []*Entry
	for _, f := range files {
		name := filepath.Base(f)
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		e, err := ParseEntry(data)
		if err != nil {
			probs = append(probs, Problem{"error", name + ": " + err.Error(), "fix the frontmatter by hand or restore the file from Git (git checkout -- " + filepath.ToSlash(filepath.Join(LedgerDir, "entries", name)) + ")"})
			continue
		}
		e.Path = filepath.ToSlash(filepath.Join(LedgerDir, "entries", name))
		if !strings.HasPrefix(name, e.ID+"-") && name != e.ID+".md" {
			probs = append(probs, Problem{"warning", fmt.Sprintf("%s holds id %s; the file name doesn't match", name, e.ID), "run `markline doctor --fix`, or rename the file so it starts with " + e.ID})
		}
		ids[e.ID] = append(ids[e.ID], name)
		entries = append(entries, e)
	}
	idList := make([]string, 0, len(ids))
	for id := range ids {
		idList = append(idList, id)
	}
	sort.Strings(idList)
	for _, id := range idList {
		if len(ids[id]) > 1 {
			probs = append(probs, Problem{"error", fmt.Sprintf("%s is used by %d files: %s", id, len(ids[id]), strings.Join(ids[id], ", ")),
				"this happens when two branches each made a change; run `markline doctor --fix` to give the newer one the next free id"})
		}
	}

	wt, err := git(l.Root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, line := range splitLines(wt) {
		if strings.HasPrefix(line, "worktree ") {
			known[filepath.Clean(strings.TrimPrefix(line, "worktree "))] = true
		}
	}
	used := map[string]bool{}
	for _, e := range entries {
		if e.Worktree == "" {
			continue
		}
		abs := l.worktreeAbs(e)
		used[abs] = true
		if e.Status == StatusLanded || e.Status == StatusAbandoned {
			continue
		}
		if _, err := os.Stat(abs); err != nil {
			probs = append(probs, Problem{"error", fmt.Sprintf("%s is %s but its worktree folder is gone (%s)", e.ID, e.Status, e.Worktree),
				fmt.Sprintf("run `markline doctor --fix` to make it again from branch %s, or `markline abandon %s`", e.Branch, e.ID)})
		} else if !known[abs] {
			probs = append(probs, Problem{"warning", fmt.Sprintf("%s's folder %s exists but Git doesn't list it as a worktree", e.ID, e.Worktree), "check the folder; run `git worktree list`"})
		}
	}
	for p := range known {
		if p == filepath.Clean(l.Root) || used[p] {
			continue
		}
		wtRoot := filepath.Clean(filepath.Join(l.Root, filepath.FromSlash(l.Config.WorktreeDir)))
		if strings.HasPrefix(p, wtRoot+string(filepath.Separator)) {
			probs = append(probs, Problem{"warning", "worktree " + p + " is in the Markline folder but no change uses it", "remove it with `git worktree remove " + p + "` if you don't need it, or run `markline migrate` to track it"})
		} else {
			probs = append(probs, Problem{"warning", "worktree " + p + " isn't tracked by Markline", "run `markline migrate` to see whether it can be brought into the ledger"})
		}
	}

	_, bad, err := l.Events()
	if err != nil {
		return nil, err
	}
	for _, n := range bad {
		probs = append(probs, Problem{"warning", fmt.Sprintf("events.jsonl line %d is not valid JSON", n), "this is often a leftover merge conflict marker; `markline doctor --fix` removes those"})
	}

	ts, err := LoadTrust(l.Root)
	if err == nil {
		for _, c := range ConfiguredCommands(l.Config, ts) {
			if !c.Trusted {
				probs = append(probs, Problem{"warning", fmt.Sprintf("%s %q is not approved, so it won't run", c.Kind, c.Name), "review it, then run `markline trust approve`"})
			}
		}
	}
	return probs, nil
}
