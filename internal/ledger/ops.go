package ledger

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// StartOptions are the inputs to Start.
type StartOptions struct {
	Title      string
	Intent     string
	Actor      string // human, claude, codex, ...
	NoWorktree bool   // track the change on the current branch instead
	MemoryRefs []string
	Profile    string   // named set of checks from config.yaml
	OnlyChecks []string // or an explicit list of check names
}

// Start creates a change entry and, by default, a branch and worktree for it.
func (l *Ledger) Start(opts StartOptions) (*Entry, error) {
	if strings.TrimSpace(opts.Title) == "" {
		return nil, errors.New("a change needs a title, e.g. markline start \"Fix login timeout\"")
	}
	if opts.Actor == "" {
		opts.Actor = "human"
	}
	if opts.Profile != "" && len(opts.OnlyChecks) > 0 {
		return nil, errors.New("pick a profile or a list of checks, not both")
	}
	if opts.Profile != "" || len(opts.OnlyChecks) > 0 {
		if _, err := l.Config.SelectChecks(opts.Profile, opts.OnlyChecks); err != nil {
			return nil, err
		}
	}
	unlock, err := l.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	id, err := l.NextID()
	if err != nil {
		return nil, err
	}
	slug := Slug(opts.Title)
	e := &Entry{
		ID:         id,
		Title:      strings.TrimSpace(opts.Title),
		Status:     StatusActive,
		Actor:      opts.Actor,
		MemoryRefs: opts.MemoryRefs,
		Profile:    opts.Profile,
		OnlyChecks: opts.OnlyChecks,
		Created:    now(),
	}

	if opts.NoWorktree {
		branch, err := currentBranch(l.Root)
		if err != nil {
			return nil, err
		}
		sha, err := headSHA(l.Root)
		if err != nil {
			return nil, err
		}
		e.Branch, e.BaseBranch, e.BaseSHA, e.HeadSHA = branch, branch, sha, sha
	} else {
		base := l.Config.BaseBranch
		sha, err := git(l.Root, "rev-parse", "--verify", "--quiet", base+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("base branch %q has no commits yet (set base_branch in .changes/config.yaml, or make a first commit)", base)
		}
		e.BaseBranch, e.BaseSHA, e.HeadSHA = base, sha, sha
		e.Branch = l.Config.BranchPrefix + strings.ToLower(id) + "-" + slug
		rel := path.Join(filepath.ToSlash(l.Config.WorktreeDir), id+"-"+slug)
		abs := filepath.Clean(filepath.Join(l.Root, filepath.FromSlash(rel)))
		if _, err := os.Stat(abs); err == nil {
			return nil, fmt.Errorf("folder %s already exists; remove it or run `markline doctor`", abs)
		}
		if _, err := git(l.Root, "worktree", "add", "-b", e.Branch, abs, base); err != nil {
			return nil, err
		}
		e.Worktree = rel
	}

	e.Body = newBody(e.ID, e.Title, opts.Intent)
	if err := l.Save(e); err != nil {
		return nil, err
	}
	detail := map[string]any{"title": e.Title, "branch": e.Branch, "base_sha": e.BaseSHA}
	if e.Worktree != "" {
		detail["worktree"] = e.Worktree
	}
	return e, l.AppendEvent(Event{ID: e.ID, Event: "created", Actor: e.Actor, Detail: detail})
}

// FileChange is one file in a change's diff.
type FileChange struct {
	Path       string `json:"path"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
	Binary     bool   `json:"binary,omitempty"`
	Untracked  bool   `json:"untracked,omitempty"`
}

// diffState is what the change looks like on disk right now.
type diffState struct {
	Head        string
	Files       []FileChange
	Commits     []string
	Fingerprint string
}

func (l *Ledger) readDiff(e *Entry) (*diffState, error) {
	dir := l.worktreeAbs(e)
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("the worktree for %s is missing (%s); run `markline doctor`", e.ID, dir)
	}
	head, err := headSHA(dir)
	if err != nil {
		return nil, err
	}
	st := &diffState{Head: head}
	// The fingerprint covers the content of the change compared with its
	// base (committed or not), so committing after verify doesn't undo it.
	fp := sha256.New()

	numstat, err := git(dir, "diff", "--numstat", "--no-renames", e.BaseSHA, "--")
	if err != nil {
		return nil, err
	}
	for _, line := range splitLines(numstat) {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 || isLedgerPath(parts[2]) {
			continue
		}
		fc := FileChange{Path: parts[2]}
		if parts[0] == "-" {
			fc.Binary = true
		} else {
			fc.Insertions, _ = strconv.Atoi(parts[0])
			fc.Deletions, _ = strconv.Atoi(parts[1])
		}
		st.Files = append(st.Files, fc)
	}
	full, err := git(dir, "diff", "--no-renames", "--binary", e.BaseSHA, "--", ".", ":(exclude)"+LedgerDir)
	if err != nil {
		return nil, err
	}
	fp.Write([]byte(full))

	untracked, err := git(dir, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	for _, p := range splitLines(untracked) {
		if isLedgerPath(p) {
			continue
		}
		fc := FileChange{Path: p, Untracked: true}
		if data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p))); err == nil {
			fp.Write([]byte("\x00" + p + "\x00"))
			fp.Write(data)
			if bytes.IndexByte(data, 0) >= 0 {
				fc.Binary = true
			} else {
				fc.Insertions = bytes.Count(data, []byte("\n"))
				if len(data) > 0 && data[len(data)-1] != '\n' {
					fc.Insertions++
				}
			}
		}
		st.Files = append(st.Files, fc)
	}
	sort.Slice(st.Files, func(i, j int) bool { return st.Files[i].Path < st.Files[j].Path })

	if e.Worktree != "" {
		log, err := git(dir, "log", "--format=%h %s", e.BaseSHA+"..HEAD")
		if err != nil {
			return nil, err
		}
		st.Commits = splitLines(log)
	}
	st.Fingerprint = hex.EncodeToString(fp.Sum(nil))
	return st, nil
}

func (st *diffState) markdown(e *Entry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "_Synced %s. Base `%s`, head `%s`._\n\n", now(), short(e.BaseSHA), short(st.Head))
	if len(st.Files) == 0 {
		b.WriteString("No files changed yet.\n")
	} else {
		b.WriteString("| File | + | - | Note |\n| --- | ---: | ---: | --- |\n")
		for _, f := range st.Files {
			note := ""
			switch {
			case f.Binary && f.Untracked:
				note = "new, binary"
			case f.Binary:
				note = "binary"
			case f.Untracked:
				note = "new, not committed"
			}
			ins, del := strconv.Itoa(f.Insertions), strconv.Itoa(f.Deletions)
			if f.Binary {
				ins, del = "-", "-"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", f.Path, ins, del, note)
		}
	}
	if len(st.Commits) > 0 {
		b.WriteString("\nCommits on the change branch:\n\n")
		for _, c := range st.Commits {
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}
	return b.String()
}

// Sync reads the change's diff and updates its entry. It never edits code.
func (l *Ledger) Sync(id string) (*Entry, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, err
	}
	if err := requireOpen(e); err != nil {
		return nil, err
	}
	if _, err := l.syncLocked(e); err != nil {
		return nil, err
	}
	return e, nil
}

func (l *Ledger) syncLocked(e *Entry) (*diffState, error) {
	st, err := l.readDiff(e)
	if err != nil {
		return nil, err
	}
	e.HeadSHA = st.Head
	e.FilesTouched = make([]string, 0, len(st.Files))
	e.Insertions, e.Deletions = 0, 0
	for _, f := range st.Files {
		e.FilesTouched = append(e.FilesTouched, f.Path)
		e.Insertions += f.Insertions
		e.Deletions += f.Deletions
	}
	e.Body = replaceBlock(e.Body, diffStart, diffEnd, st.markdown(e), "Diff summary")
	if err := l.Save(e); err != nil {
		return nil, err
	}
	return st, l.AppendEvent(Event{ID: e.ID, Event: "synced", Detail: map[string]any{
		"head_sha": e.HeadSHA, "files": len(e.FilesTouched), "insertions": e.Insertions, "deletions": e.Deletions,
	}})
}

// UntrustedError lists commands a person still has to approve.
type UntrustedError struct{ Commands []CommandStatus }

func (u *UntrustedError) Error() string {
	var names []string
	for _, c := range u.Commands {
		names = append(names, fmt.Sprintf("%s %q (%s)", c.Kind, c.Name, c.Command))
	}
	return "not approved yet: " + strings.Join(names, ", ") +
		". A person must review and approve these by running `markline trust approve` in a terminal"
}

// CheckRun is the full result of one check, including its output.
type CheckRun struct {
	CheckResult
	Command string `json:"command"`
	Output  string `json:"output"`
}

// Verify syncs the change, then runs every configured check inside the
// change's worktree. All checks must be approved first.
func (l *Ledger) Verify(id string) (*Entry, []CheckRun, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, nil, err
	}
	if e.Status != StatusActive && e.Status != StatusVerified {
		return nil, nil, fmt.Errorf("%s is %s; only active or verified changes can be verified", e.ID, e.Status)
	}
	if len(l.Config.Checks) == 0 {
		return nil, nil, errors.New("no checks are set up: add some under `checks:` in .changes/config.yaml, then run `markline trust approve`")
	}
	checks, err := l.Config.SelectChecks(e.Profile, e.OnlyChecks)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w; pick others with `markline verify %s --profile NAME`", e.ID, err, e.ID)
	}
	if len(checks) == 0 {
		return nil, nil, fmt.Errorf("%s has no checks to run", e.ID)
	}
	ts, err := LoadTrust(l.Root)
	if err != nil {
		return nil, nil, err
	}
	var untrusted []CommandStatus
	for _, c := range checks {
		if !ts.IsTrusted(c.Run) {
			untrusted = append(untrusted, CommandStatus{Kind: "check", Name: c.Name, Command: c.Run, SHA256: CommandHash(c.Run)})
		}
	}
	if len(untrusted) > 0 {
		return nil, nil, &UntrustedError{untrusted}
	}
	st, err := l.syncLocked(e)
	if err != nil {
		return nil, nil, err
	}

	dir := l.worktreeAbs(e)
	var runs []CheckRun
	allPassed := true
	for _, c := range checks {
		r := runCheck(dir, c)
		runs = append(runs, r)
		if !r.Passed {
			allPassed = false
		}
	}

	e.Checks = nil
	var md strings.Builder
	for _, r := range runs {
		e.Checks = append(e.Checks, r.CheckResult)
		mark := "PASS"
		if !r.Passed {
			mark = "FAIL"
		}
		fmt.Fprintf(&md, "### %s `%s` (exit %d, %dms)\n\n", mark, r.Name, r.ExitCode, r.DurationMS)
		fmt.Fprintf(&md, "Command: `%s`  \nSHA-256: `%s`  \nRan at: %s\n\n", r.Command, r.CommandSHA256, r.RanAt)
		if out := strings.TrimSpace(r.Output); out != "" {
			fmt.Fprintf(&md, "```text\n%s\n```\n\n", lastLines(out, 30))
		}
	}
	if label := checkPlanLabel(e); label != "" {
		md.WriteString("_Checks picked: " + label + "._\n\n")
	}
	e.Body = replaceBlock(e.Body, checksStart, checksEnd, md.String(), "Verification")
	if allPassed {
		e.Status = StatusVerified
		e.VerifiedHash = st.Fingerprint
	} else {
		e.Status = StatusActive
		e.VerifiedHash = ""
	}
	if err := l.Save(e); err != nil {
		return nil, nil, err
	}
	results := map[string]any{}
	for _, r := range runs {
		results[r.Name] = r.ExitCode
	}
	return e, runs, l.AppendEvent(Event{ID: e.ID, Event: "verified", Detail: map[string]any{
		"passed": allPassed, "head_sha": e.HeadSHA, "exit_codes": results,
	}})
}

func checkPlanLabel(e *Entry) string {
	switch {
	case len(e.OnlyChecks) > 0:
		return "only " + strings.Join(e.OnlyChecks, ", ") + " (plus any required checks)"
	case e.Profile != "":
		return "profile " + e.Profile
	}
	return ""
}

// CheckPlan lists the names of the checks a change will run.
func (l *Ledger) CheckPlan(e *Entry) ([]string, error) {
	checks, err := l.Config.SelectChecks(e.Profile, e.OnlyChecks)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, c := range checks {
		names = append(names, c.Name)
	}
	return names, nil
}

// SetChecks picks which checks a change runs: a profile, or a list of
// names. Changing the choice undoes an earlier verify.
func (l *Ledger) SetChecks(id, profile string, only []string) (*Entry, error) {
	if profile != "" && len(only) > 0 {
		return nil, errors.New("pick a profile or a list of checks, not both")
	}
	if _, err := l.Config.SelectChecks(profile, only); err != nil {
		return nil, err
	}
	unlock, err := l.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, err
	}
	if err := requireOpen(e); err != nil {
		return nil, err
	}
	if e.Profile == profile && strings.Join(e.OnlyChecks, ",") == strings.Join(only, ",") {
		return e, nil
	}
	e.Profile, e.OnlyChecks = profile, only
	if e.Status == StatusVerified || e.Status == StatusSubmitted {
		e.Status, e.VerifiedHash = StatusActive, ""
	}
	if err := l.Save(e); err != nil {
		return nil, err
	}
	return e, l.AppendEvent(Event{ID: e.ID, Event: "checks_picked", Detail: map[string]any{"profile": profile, "only": only}})
}

func runCheck(dir string, c Check) CheckRun {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout())
	defer cancel()
	cmd := shellCommand(ctx, c.Run)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	start := time.Now()
	err := cmd.Run()
	r := CheckRun{
		CheckResult: CheckResult{
			Name:          c.Name,
			CommandSHA256: CommandHash(c.Run),
			RanAt:         start.UTC().Format(time.RFC3339),
			DurationMS:    time.Since(start).Milliseconds(),
		},
		Command: c.Run,
		Output:  out.String(),
	}
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		r.ExitCode = -1
		r.Output += fmt.Sprintf("\n[markline] stopped after the %s timeout\n", c.timeout())
	case err != nil:
		r.ExitCode = -1
		if cmd.ProcessState != nil {
			r.ExitCode = cmd.ProcessState.ExitCode()
		}
		if r.ExitCode == -1 {
			r.Output += "\n[markline] could not run: " + err.Error() + "\n"
		}
	}
	r.Passed = r.ExitCode == 0
	return r
}

// Submit marks a verified change as ready for a person to land.
// It refuses if anything changed since the checks ran.
func (l *Ledger) Submit(id string) (*Entry, []string, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, nil, err
	}
	if e.Status != StatusVerified {
		return nil, nil, fmt.Errorf("%s is %s; run `markline verify %s` until all checks pass, then submit", e.ID, e.Status, e.ID)
	}
	st, err := l.readDiff(e)
	if err != nil {
		return nil, nil, err
	}
	if st.Fingerprint != e.VerifiedHash {
		return nil, nil, fmt.Errorf("files changed since %s was verified; run `markline verify %s` again", e.ID, e.ID)
	}
	e.Status = StatusSubmitted
	if err := l.Save(e); err != nil {
		return nil, nil, err
	}
	if err := l.AppendEvent(Event{ID: e.ID, Event: "submitted", Actor: e.Actor}); err != nil {
		return nil, nil, err
	}
	warnings := l.runHook("on_submit", l.Config.Hooks.OnSubmit, e)
	return e, warnings, nil
}

// LandOptions are the inputs to Land.
type LandOptions struct {
	NoCommit   bool // don't commit the ledger files after landing
	KeepBranch bool // don't delete the change branch after merging
}

// Land merges a verified or submitted change into its base branch, removes
// its worktree and seals the entry. The CLI only calls this after a person
// confirmed it in a terminal.
func (l *Ledger) Land(id string, opts LandOptions) (*Entry, []string, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, nil, err
	}
	if e.Status != StatusVerified && e.Status != StatusSubmitted {
		return nil, nil, fmt.Errorf("%s is %s; only verified or submitted changes can be landed", e.ID, e.Status)
	}
	dir := l.worktreeAbs(e)
	if e.Worktree != "" {
		if dirty, err := dirtyPaths(dir); err != nil {
			return nil, nil, err
		} else if len(dirty) > 0 {
			return nil, nil, fmt.Errorf("the worktree has uncommitted files (%s); commit them on branch %s, run `markline verify %s`, then land", strings.Join(dirty, ", "), e.Branch, e.ID)
		}
	}
	st, err := l.readDiff(e)
	if err != nil {
		return nil, nil, err
	}
	if st.Fingerprint != e.VerifiedHash {
		return nil, nil, fmt.Errorf("files changed since %s was verified; run `markline verify %s` again", e.ID, e.ID)
	}

	var warnings []string
	if e.Worktree != "" {
		cur, err := currentBranch(l.Root)
		if err != nil {
			return nil, nil, err
		}
		if cur != e.BaseBranch {
			return nil, nil, fmt.Errorf("the main folder is on branch %s; switch it to %s first (git switch %s)", cur, e.BaseBranch, e.BaseBranch)
		}
		if dirty, err := dirtyPaths(l.Root); err != nil {
			return nil, nil, err
		} else if len(dirty) > 0 {
			return nil, nil, fmt.Errorf("the main folder has uncommitted files (%s); commit or stash them first", strings.Join(dirty, ", "))
		}
		// Agents must not edit the ledger from their branch.
		if touched, err := git(l.Root, "diff", "--name-only", e.BaseSHA, e.Branch, "--", LedgerDir); err != nil {
			return nil, nil, err
		} else if touched != "" {
			return nil, nil, fmt.Errorf("branch %s changes files under %s/ (%s); only Markline may write there, so undo those edits on the branch first", e.Branch, LedgerDir, strings.Join(splitLines(touched), ", "))
		}
		msg := fmt.Sprintf("Land %s: %s", e.ID, e.Title)
		if _, err := git(l.Root, "merge", "--no-ff", "--no-edit", "-m", msg, e.Branch); err != nil {
			git(l.Root, "merge", "--abort")
			return nil, nil, fmt.Errorf("merge failed, nothing was changed (%v); fix the conflict on branch %s, verify again, then land", err, e.Branch)
		}
		if _, err := git(l.Root, "worktree", "remove", dir); err != nil {
			warnings = append(warnings, "merged, but could not remove the worktree: "+err.Error())
		}
		if !opts.KeepBranch {
			if _, err := git(l.Root, "branch", "-d", e.Branch); err != nil {
				warnings = append(warnings, "merged, but could not delete the branch: "+err.Error())
			}
		}
	} else if dirty, err := dirtyPaths(l.Root); err != nil {
		return nil, nil, err
	} else if len(dirty) > 0 {
		return nil, nil, fmt.Errorf("there are uncommitted files (%s); commit them, run `markline verify %s`, then land", strings.Join(dirty, ", "), e.ID)
	}

	landed, err := headSHA(l.Root)
	if err != nil {
		return nil, nil, err
	}
	e.LandedSHA = landed
	e.Status = StatusLanded
	e.Body = strings.TrimRight(e.Body, "\n") + fmt.Sprintf("\n\n_Landed %s into `%s` at `%s`._\n", now(), e.BaseBranch, short(landed))
	if err := l.Save(e); err != nil {
		return nil, nil, err
	}
	if err := l.AppendEvent(Event{ID: e.ID, Event: "landed", Actor: "human", Detail: map[string]any{"landed_sha": landed, "base_branch": e.BaseBranch}}); err != nil {
		return nil, nil, err
	}
	if err := l.WriteMap(); err != nil {
		warnings = append(warnings, "could not update MAP.md: "+err.Error())
	}
	if !opts.NoCommit {
		paths := []string{e.Path, LedgerDir + "/events.jsonl", LedgerDir + "/MAP.md"}
		args := append([]string{"add", "--"}, paths...)
		if _, err := git(l.Root, args...); err == nil {
			args = append([]string{"commit", "--quiet", "-m", "markline: record " + e.ID + " landed", "--"}, paths...)
			if _, err := git(l.Root, args...); err != nil {
				warnings = append(warnings, "landed, but could not commit the ledger files: "+err.Error())
			}
		} else {
			warnings = append(warnings, "landed, but could not stage the ledger files: "+err.Error())
		}
	}
	warnings = append(warnings, l.runHook("on_land", l.Config.Hooks.OnLand, e)...)
	return e, warnings, nil
}

// Abandon closes a change without landing it. The branch is kept so no work is lost.
func (l *Ledger) Abandon(id string, force bool) (*Entry, []string, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, nil, err
	}
	if err := requireOpen(e); err != nil {
		return nil, nil, err
	}
	var warnings []string
	if e.Worktree != "" {
		dir := l.worktreeAbs(e)
		if _, statErr := os.Stat(dir); statErr == nil {
			dirty, err := dirtyPaths(dir)
			if err != nil {
				return nil, nil, err
			}
			if len(dirty) > 0 && !force {
				return nil, nil, fmt.Errorf("the worktree has uncommitted files (%s); commit them, or use --force to throw them away", strings.Join(dirty, ", "))
			}
			args := []string{"worktree", "remove", dir}
			if force {
				args = []string{"worktree", "remove", "--force", dir}
			}
			if _, err := git(l.Root, args...); err != nil {
				return nil, nil, err
			}
		}
		warnings = append(warnings, fmt.Sprintf("branch %s was kept; delete it with `git branch -D %s` when you're sure", e.Branch, e.Branch))
	}
	e.Status = StatusAbandoned
	if err := l.Save(e); err != nil {
		return nil, nil, err
	}
	return e, warnings, l.AppendEvent(Event{ID: e.ID, Event: "abandoned"})
}

func requireOpen(e *Entry) error {
	if e.Status == StatusLanded || e.Status == StatusAbandoned {
		return fmt.Errorf("%s is already %s", e.ID, e.Status)
	}
	return nil
}

// HookPayload is the JSON a hook receives on standard input.
type HookPayload struct {
	Event        string   `json:"event"`
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Status       string   `json:"status"`
	Actor        string   `json:"actor"`
	Branch       string   `json:"branch"`
	BaseBranch   string   `json:"base_branch"`
	HeadSHA      string   `json:"head_sha"`
	LandedSHA    string   `json:"landed_sha,omitempty"`
	FilesTouched []string `json:"files_touched"`
	Insertions   int      `json:"insertions"`
	Deletions    int      `json:"deletions"`
	ChecksPassed bool     `json:"checks_passed"`
	MemoryRefs   []string `json:"memory_refs"`
	EntryPath    string   `json:"entry_path"`
}

func (l *Ledger) runHook(name, command string, e *Entry) []string {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	ts, err := LoadTrust(l.Root)
	if err != nil {
		return []string{"hook " + name + " skipped: " + err.Error()}
	}
	if !ts.IsTrusted(command) {
		return []string{fmt.Sprintf("hook %s skipped because it isn't approved yet (run `markline trust approve`)", name)}
	}
	passed := len(e.Checks) > 0
	for _, c := range e.Checks {
		passed = passed && c.Passed
	}
	payload, _ := json.Marshal(HookPayload{
		Event: strings.TrimPrefix(name, "on_"), ID: e.ID, Title: e.Title, Status: e.Status, Actor: e.Actor,
		Branch: e.Branch, BaseBranch: e.BaseBranch, HeadSHA: e.HeadSHA, LandedSHA: e.LandedSHA,
		FilesTouched: e.FilesTouched, Insertions: e.Insertions, Deletions: e.Deletions,
		ChecksPassed: passed, MemoryRefs: e.MemoryRefs, EntryPath: e.Path,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := shellCommand(ctx, command)
	cmd.Dir = l.Root
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Env = append(os.Environ(), "MARKLINE_EVENT="+name, "MARKLINE_ID="+e.ID)
	out, err := cmd.CombinedOutput()
	l.AppendEvent(Event{ID: e.ID, Event: "hook_" + name, Detail: map[string]any{"ok": err == nil}})
	if err != nil {
		return []string{fmt.Sprintf("hook %s failed: %v\n%s", name, err, lastLines(string(out), 10))}
	}
	return nil
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return fmt.Sprintf("... (%d earlier lines cut)\n", len(lines)-n) + strings.Join(lines[len(lines)-n:], "\n")
}
