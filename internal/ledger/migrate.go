package ledger

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Migration brings work that already exists in Git into the ledger:
// every extra worktree (and, if asked, every local branch that isn't merged
// yet) becomes an active change entry. Branches are never renamed and no
// code is changed. Planning changes nothing; only Migrate writes.

// MigrateItem is one worktree or branch that migrate looked at.
type MigrateItem struct {
	Source   string `json:"source"` // "worktree" or "branch"
	Branch   string `json:"branch,omitempty"`
	Worktree string `json:"worktree,omitempty"` // absolute folder, if any
	Action   string `json:"action"`             // "import" or "skip"
	Reason   string `json:"reason,omitempty"`
	Title    string `json:"title,omitempty"`
	ID       string `json:"id,omitempty"` // set after import
	Note     string `json:"note,omitempty"`
}

type gitWorktree struct {
	Path     string
	Branch   string // short name, empty when detached
	Detached bool
	Bare     bool
	Prunable bool
}

func listWorktrees(root string) ([]gitWorktree, error) {
	out, err := git(root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []gitWorktree
	var cur *gitWorktree
	for _, line := range splitLines(out) {
		switch {
		case strings.HasPrefix(line, "worktree "):
			list = append(list, gitWorktree{Path: filepath.Clean(strings.TrimPrefix(line, "worktree "))})
			cur = &list[len(list)-1]
		case cur == nil:
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		case strings.HasPrefix(line, "prunable"):
			cur.Prunable = true
		}
	}
	return list, nil
}

var branchNoise = regexp.MustCompile(`^(feature|feat|fix|bugfix|hotfix|chore|wip|dev|task|topic)[/_-]`)

// titleFromBranch turns "feature/login-timeout" into "Login timeout".
func titleFromBranch(branch string) string {
	name := branch
	if i := strings.LastIndex(name, "/"); i >= 0 && branchNoise.MatchString(strings.ToLower(name[:i+1])) {
		name = name[i+1:]
	}
	name = branchNoise.ReplaceAllString(name, "")
	name = strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(name)
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		name = branch
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// PlanMigration lists what migrate would do, without changing anything.
func (l *Ledger) PlanMigration(includeBranches bool) ([]MigrateItem, error) {
	entries, err := l.Entries()
	if err != nil {
		return nil, err
	}
	trackedBranch := map[string]string{}
	trackedPath := map[string]string{}
	for _, e := range entries {
		if e.Worktree != "" {
			trackedBranch[e.Branch] = e.ID
			trackedPath[strings.ToLower(l.worktreeAbs(e))] = e.ID
		}
	}
	base := l.Config.BaseBranch
	if _, err := git(l.Root, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
		return nil, fmt.Errorf("base branch %q has no commits; set base_branch in .changes/config.yaml first", base)
	}
	worktrees, err := listWorktrees(l.Root)
	if err != nil {
		return nil, err
	}

	var items []MigrateItem
	checkedOut := map[string]string{} // branch -> folder
	for _, w := range worktrees {
		if w.Branch != "" {
			checkedOut[w.Branch] = w.Path
		}
		if SamePath(w.Path, l.Root) && SamePath(l.Root, w.Path) {
			continue // the main folder itself
		}
		it := MigrateItem{Source: "worktree", Branch: w.Branch, Worktree: w.Path, Action: "skip"}
		switch {
		case w.Bare:
			it.Reason = "bare repository entry"
		case w.Prunable:
			it.Reason = "its folder is gone; run `git worktree prune`"
		case w.Detached:
			it.Reason = "detached HEAD; check out a branch in that folder first (git switch -c NAME)"
		case trackedPath[strings.ToLower(w.Path)] != "":
			it.Reason = "already tracked as " + trackedPath[strings.ToLower(w.Path)]
		case trackedBranch[w.Branch] != "":
			it.Reason = "branch already tracked as " + trackedBranch[w.Branch]
		case w.Branch == base:
			it.Reason = "it has the base branch checked out"
		default:
			if _, err := git(l.Root, "merge-base", base, w.Branch); err != nil {
				it.Reason = "no shared history with " + base
			} else {
				it.Action = "import"
				it.Title = titleFromBranch(w.Branch)
			}
		}
		items = append(items, it)
	}

	if includeBranches {
		out, err := git(l.Root, "for-each-ref", "--format=%(refname:short)", "refs/heads")
		if err != nil {
			return nil, err
		}
		for _, b := range splitLines(out) {
			if b == base {
				continue
			}
			if folder, ok := checkedOut[b]; ok {
				if SamePath(folder, l.Root) && SamePath(l.Root, folder) {
					items = append(items, MigrateItem{Source: "branch", Branch: b, Action: "skip",
						Reason: "checked out in your main folder; switch the main folder to " + base + " first"})
				}
				continue // a worktree item already covers it
			}
			it := MigrateItem{Source: "branch", Branch: b, Action: "skip"}
			switch {
			case trackedBranch[b] != "":
				it.Reason = "already tracked as " + trackedBranch[b]
			default:
				ahead, err := git(l.Root, "rev-list", "--count", base+".."+b)
				switch {
				case err != nil:
					it.Reason = "could not compare with " + base
				case ahead == "0":
					it.Reason = "already merged into " + base + " (nothing new on it)"
				default:
					if _, err := git(l.Root, "merge-base", base, b); err != nil {
						it.Reason = "no shared history with " + base
					} else {
						it.Action = "import"
						it.Title = titleFromBranch(b)
						word := " commits"
						if ahead == "1" {
							word = " commit"
						}
						it.Note = ahead + word + " not in " + base + "; a worktree will be made for it"
					}
				}
			}
			items = append(items, it)
		}
	}
	return items, nil
}

// Migrate imports everything PlanMigration marks as "import".
func (l *Ledger) Migrate(includeBranches bool, actor string) ([]MigrateItem, error) {
	if actor == "" {
		actor = "human"
	}
	unlock, err := l.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	items, err := l.PlanMigration(includeBranches)
	if err != nil {
		return nil, err
	}
	for i := range items {
		it := &items[i]
		if it.Action != "import" {
			continue
		}
		id, err := l.NextID()
		if err != nil {
			return items, err
		}
		baseSHA, err := git(l.Root, "merge-base", l.Config.BaseBranch, it.Branch)
		if err != nil {
			return items, err
		}
		slug := Slug(it.Title)
		folder := it.Worktree
		if it.Source == "branch" {
			rel := path.Join(filepath.ToSlash(l.Config.WorktreeDir), id+"-"+slug)
			folder = filepath.Clean(filepath.Join(l.Root, filepath.FromSlash(rel)))
			if _, err := os.Stat(folder); err == nil {
				it.Action, it.Reason = "skip", "folder "+folder+" already exists"
				continue
			}
			if _, err := git(l.Root, "worktree", "add", folder, it.Branch); err != nil {
				it.Action, it.Reason = "skip", err.Error()
				continue
			}
			it.Worktree = folder
		}
		stored := filepath.ToSlash(folder)
		if rel, err := filepath.Rel(l.Root, folder); err == nil {
			stored = filepath.ToSlash(rel)
		}
		e := &Entry{
			ID: id, Title: it.Title, Status: StatusActive, Actor: actor,
			Branch: it.Branch, BaseBranch: l.Config.BaseBranch, Worktree: stored,
			BaseSHA: baseSHA, HeadSHA: baseSHA, Created: now(),
		}
		e.Body = newBody(id, it.Title, fmt.Sprintf("_Imported by `markline migrate` from existing %s `%s`. Describe what this change is for._", it.Source, it.Branch))
		if err := l.Save(e); err != nil {
			return items, err
		}
		if err := l.AppendEvent(Event{ID: id, Event: "migrated", Actor: actor, Detail: map[string]any{
			"source": it.Source, "branch": it.Branch, "worktree": stored, "base_sha": baseSHA,
		}}); err != nil {
			return items, err
		}
		it.ID = id
		if _, err := l.syncLocked(e); err != nil {
			it.Note = strings.TrimSpace(it.Note + "; imported, but sync failed: " + err.Error())
		}
	}
	return items, nil
}
