package ledger

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Fix is one repair that `doctor --fix` made or could not make.
type Fix struct {
	Problem string `json:"problem"`
	Done    bool   `json:"done"`
	Detail  string `json:"detail"`
}

// conflictMarker matches the lines Git leaves in a file after a merge
// conflict. They are the only lines doctor --fix ever removes from the log.
func conflictMarker(line string) bool {
	return strings.HasPrefix(line, "<<<<<<< ") || line == "<<<<<<<" ||
		line == "=======" ||
		strings.HasPrefix(line, ">>>>>>> ") || line == ">>>>>>>" ||
		strings.HasPrefix(line, "||||||| ")
}

// FixProblems repairs what can be repaired safely and without guessing:
// duplicate ids, file names that don't match their id, worktree folders
// that were deleted while the branch still exists, conflict-marker lines in
// events.jsonl, and MAP.md. It never deletes a branch, a commit or an
// entry, never approves a command, and never imports untracked work.
// Everything it writes is in .changes/ and can be reviewed with git diff.
func (l *Ledger) FixProblems() ([]Fix, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	var fixes []Fix
	f, err := l.fixEventLog()
	if err != nil {
		return fixes, err
	}
	fixes = append(fixes, f...)

	f, err = l.fixEntries()
	if err != nil {
		return fixes, err
	}
	fixes = append(fixes, f...)

	f, err = l.fixWorktrees()
	if err != nil {
		return fixes, err
	}
	fixes = append(fixes, f...)

	// MAP.md is generated, so rebuilding it also clears any conflict in it.
	return fixes, l.WriteMap()
}

func (l *Ledger) fixEventLog() ([]Fix, error) {
	path := l.dir("events.jsonl")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var kept []string
	removed := 0
	for _, line := range lines {
		if conflictMarker(strings.TrimSpace(line)) {
			removed++
			continue
		}
		kept = append(kept, line)
	}
	if removed == 0 {
		return nil, nil
	}
	if err := writeFileAtomic(path, []byte(strings.Join(kept, "\n"))); err != nil {
		return nil, err
	}
	fixes := []Fix{{Problem: "events.jsonl had merge conflict markers", Done: true,
		Detail: fmt.Sprintf("removed %d marker lines; both sides of the conflict were kept", removed)}}
	if _, bad, _ := l.Events(); len(bad) > 0 {
		fixes = append(fixes, Fix{Problem: fmt.Sprintf("events.jsonl still has %d lines that aren't valid JSON", len(bad)),
			Detail: "these aren't conflict markers, so they were left alone; look at them with `markline doctor`"})
	}
	return fixes, nil
}

type fileEntry struct {
	name string // file name in entries/
	e    *Entry
}

func (l *Ledger) fixEntries() ([]Fix, error) {
	files, err := filepath.Glob(l.dir("entries", "*.md"))
	if err != nil {
		return nil, err
	}
	var all []fileEntry
	maxID := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		e, err := ParseEntry(data)
		if err != nil {
			continue // doctor reports these; they need a person
		}
		all = append(all, fileEntry{filepath.Base(f), e})
		if n := IDNumber(e.ID); n > maxID {
			maxID = n
		}
	}
	events, _, err := l.Events()
	if err != nil {
		return nil, err
	}
	for _, ev := range events {
		if n := IDNumber(ev.ID); n > maxID {
			maxID = n
		}
	}

	// Oldest entry keeps a shared id; the others get new numbers.
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].e.Created != all[j].e.Created {
			return all[i].e.Created < all[j].e.Created
		}
		return all[i].name < all[j].name
	})
	seen := map[string]bool{}
	var fixes []Fix
	for _, fe := range all {
		e, oldName := fe.e, fe.name
		oldID := e.ID
		renumber := seen[oldID]
		seen[oldID] = true
		if renumber {
			maxID++
			e.ID = FormatID(maxID)
			e.Body = strings.Replace(e.Body, "# "+oldID+":", "# "+e.ID+":", 1)
		}
		wantPrefix := e.ID + "-"
		if !renumber && (strings.HasPrefix(oldName, wantPrefix) || oldName == e.ID+".md") {
			continue
		}
		newName := e.ID + "-" + Slug(e.Title) + ".md"
		if renumber {
			seen[e.ID] = true
		}
		newPath := l.dir("entries", newName)
		if _, err := os.Stat(newPath); err == nil {
			fixes = append(fixes, Fix{Problem: oldName + " needs renaming", Detail: newName + " already exists, so it was left alone"})
			continue
		}
		e.Path = filepath.ToSlash(filepath.Join(LedgerDir, "entries", newName))
		if err := l.Save(e); err != nil {
			return fixes, err
		}
		if err := os.Remove(l.dir("entries", oldName)); err != nil {
			return fixes, err
		}
		if renumber {
			if err := l.AppendEvent(Event{ID: e.ID, Event: "renumbered", Actor: "markline",
				Detail: map[string]any{"from": oldID, "file": newName}}); err != nil {
				return fixes, err
			}
			fixes = append(fixes, Fix{Problem: oldID + " was used twice", Done: true,
				Detail: fmt.Sprintf("%s (\"%s\") is now %s in %s; its branch %s keeps its name", oldName, e.Title, e.ID, newName, e.Branch)})
		} else {
			fixes = append(fixes, Fix{Problem: oldName + " didn't match its id " + e.ID, Done: true, Detail: "renamed to " + newName})
		}
	}
	return fixes, nil
}

func (l *Ledger) fixWorktrees() ([]Fix, error) {
	entries, err := l.Entries()
	if err != nil {
		return nil, err
	}
	pruned := false
	var fixes []Fix
	for _, e := range entries {
		if e.Worktree == "" || e.Status == StatusLanded || e.Status == StatusAbandoned {
			continue
		}
		abs := l.worktreeAbs(e)
		if _, err := os.Stat(abs); err == nil {
			continue
		}
		problem := fmt.Sprintf("%s's worktree folder is gone", e.ID)
		if _, err := git(l.Root, "rev-parse", "--verify", "--quiet", "refs/heads/"+e.Branch); err != nil {
			fixes = append(fixes, Fix{Problem: problem, Detail: "its branch " + e.Branch + " is gone too, so there's nothing to bring back; run `markline abandon " + e.ID + "`"})
			continue
		}
		if !pruned {
			if _, err := git(l.Root, "worktree", "prune"); err != nil {
				return fixes, err
			}
			pruned = true
		}
		if _, err := git(l.Root, "worktree", "add", abs, e.Branch); err != nil {
			fixes = append(fixes, Fix{Problem: problem, Detail: "couldn't bring it back: " + err.Error()})
			continue
		}
		if err := l.AppendEvent(Event{ID: e.ID, Event: "worktree_restored", Actor: "markline", Detail: map[string]any{"worktree": e.Worktree}}); err != nil {
			return fixes, err
		}
		fixes = append(fixes, Fix{Problem: problem, Done: true,
			Detail: "made it again from branch " + e.Branch + "; files that were never committed are not recoverable"})
	}
	return fixes, nil
}
