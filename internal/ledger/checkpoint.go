package ledger

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Checkpoints are Git commits on a change's branch, shown and made in plain
// English for people who are new to Git (the part of Git Clerk that
// Markline keeps). Going back never deletes anything: it saves unsaved work
// first, then adds a new checkpoint that puts the files back as they were.

// Checkpoint is one commit on a change's branch, numbered from 1.
type Checkpoint struct {
	N       int      `json:"n"`
	SHA     string   `json:"sha"`
	When    string   `json:"when"`
	Message string   `json:"message"`
	Files   []string `json:"files"`
}

const notLedger = ":(exclude)" + LedgerDir

func (l *Ledger) changeDir(e *Entry) (string, error) {
	if err := requireOpen(e); err != nil {
		return "", err
	}
	dir := l.worktreeAbs(e)
	if e.Worktree == "" {
		branch, err := currentBranch(dir)
		if err != nil {
			return "", err
		}
		if branch != e.Branch {
			return "", fmt.Errorf("%s is tracked on branch %s, but your folder is on %s; switch back with `git switch %s`", e.ID, e.Branch, branch, e.Branch)
		}
	}
	return dir, nil
}

// Checkpoints lists the checkpoints of a change, oldest first.
func (l *Ledger) Checkpoints(id string) ([]Checkpoint, error) {
	e, err := l.Get(id)
	if err != nil {
		return nil, err
	}
	dir, err := l.changeDir(e)
	if err != nil {
		return nil, err
	}
	return listCheckpoints(dir, e.BaseSHA)
}

func listCheckpoints(dir, base string) ([]Checkpoint, error) {
	out, err := git(dir, "log", "--reverse", "--no-merges", "--format=%x1e%H%x1f%cI%x1f%s", "--name-only", base+"..HEAD")
	if err != nil {
		return nil, err
	}
	var list []Checkpoint
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		lines := strings.Split(rec, "\n")
		parts := strings.SplitN(lines[0], "\x1f", 3)
		if len(parts) != 3 {
			continue
		}
		cp := Checkpoint{N: len(list) + 1, SHA: parts[0], When: parts[1], Message: parts[2], Files: []string{}}
		for _, f := range lines[1:] {
			if f = strings.TrimSpace(f); f != "" && !isLedgerPath(f) {
				cp.Files = append(cp.Files, f)
			}
		}
		list = append(list, cp)
	}
	return list, nil
}

// SaveCheckpoint commits everything changed in the change's folder. With no
// message, it writes one from the file names.
func (l *Ledger) SaveCheckpoint(id, message string) (*Checkpoint, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, err
	}
	dir, err := l.changeDir(e)
	if err != nil {
		return nil, err
	}
	cp, err := saveCheckpoint(dir, e.BaseSHA, message)
	if err != nil {
		return nil, err
	}
	if _, err := l.syncLocked(e); err != nil {
		return cp, err
	}
	return cp, l.AppendEvent(Event{ID: e.ID, Event: "checkpoint", Detail: map[string]any{"n": cp.N, "sha": cp.SHA}})
}

var errNothingToSave = errors.New("nothing new to save: no files changed since the last checkpoint")

func saveCheckpoint(dir, base, message string) (*Checkpoint, error) {
	changed, err := dirtyPaths(dir)
	if err != nil {
		return nil, err
	}
	if len(changed) == 0 {
		return nil, errNothingToSave
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = autoMessage(changed)
	}
	if _, err := git(dir, "add", "-A", "--", ".", notLedger); err != nil {
		return nil, err
	}
	if _, err := git(dir, "commit", "-q", "-m", message, "--", ".", notLedger); err != nil {
		if strings.Contains(err.Error(), "tell me who you are") || strings.Contains(err.Error(), "user.email") {
			return nil, errors.New("Git doesn't know your name yet. Run these once, with your own name and email:\n  git config --global user.name \"Your Name\"\n  git config --global user.email \"you@example.com\"")
		}
		return nil, err
	}
	list, err := listCheckpoints(dir, base)
	if err != nil || len(list) == 0 {
		return nil, fmt.Errorf("saved, but couldn't read it back: %v", err)
	}
	return &list[len(list)-1], nil
}

func autoMessage(files []string) string {
	shown := files
	if len(shown) > 3 {
		shown = shown[:3]
	}
	msg := fmt.Sprintf("Changed %d file", len(files))
	if len(files) != 1 {
		msg += "s"
	}
	msg += ": " + strings.Join(shown, ", ")
	if extra := len(files) - len(shown); extra > 0 {
		msg += fmt.Sprintf(" and %d more", extra)
	}
	return msg
}

// GoBack puts the change's files back the way they were at checkpoint n.
// Unsaved work is saved as a checkpoint first, and going back is itself a
// new checkpoint, so it can be undone with another GoBack.
func (l *Ledger) GoBack(id string, n int) (*Checkpoint, string, error) {
	unlock, err := l.Lock()
	if err != nil {
		return nil, "", err
	}
	defer unlock()
	e, err := l.Get(id)
	if err != nil {
		return nil, "", err
	}
	dir, err := l.changeDir(e)
	if err != nil {
		return nil, "", err
	}
	list, err := listCheckpoints(dir, e.BaseSHA)
	if err != nil {
		return nil, "", err
	}
	var target string
	var label string
	switch {
	case n == 0:
		target, label = e.BaseSHA, "the start of the change"
	case n >= 1 && n <= len(list):
		target, label = list[n-1].SHA, fmt.Sprintf("checkpoint %d (%s)", n, list[n-1].Message)
	default:
		return nil, "", fmt.Errorf("%s has checkpoints 1 to %d (0 means the start); there's no checkpoint %d", e.ID, len(list), n)
	}
	note := ""
	if _, err := saveCheckpoint(dir, e.BaseSHA, "Unsaved work before going back to "+label); err == nil {
		note = "Your unsaved work was saved first as its own checkpoint."
	} else if !errors.Is(err, errNothingToSave) {
		return nil, "", err
	}
	if _, err := git(dir, "restore", "--source="+target, "--staged", "--worktree", "--", ".", notLedger); err != nil {
		return nil, "", err
	}
	cp, err := saveCheckpoint(dir, e.BaseSHA, "Went back to "+label)
	if errors.Is(err, errNothingToSave) {
		return nil, note, fmt.Errorf("the files already match %s", label)
	}
	if err != nil {
		return nil, note, err
	}
	if _, err := l.syncLocked(e); err != nil {
		return cp, note, err
	}
	return cp, note, l.AppendEvent(Event{ID: e.ID, Event: "went_back", Detail: map[string]any{"to": n, "sha": cp.SHA}})
}

// PlainTime turns an RFC 3339 time into "5 minutes ago", "today at 3:04 PM",
// "yesterday at 9:10 AM" or "Dec 3 at 9:10 AM", in local time.
func PlainTime(ts string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	t = t.In(now.Location())
	d := now.Sub(t)
	switch {
	case d < time.Minute && d > -time.Minute:
		return "just now"
	case d < time.Hour && d > 0:
		m := int(d.Minutes())
		if m == 1 {
			return "1 minute ago"
		}
		return strconv.Itoa(m) + " minutes ago"
	}
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	clock := t.Format("3:04 PM")
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return "today at " + clock
	case now.AddDate(0, 0, -1).Format("2006-01-02") == t.Format("2006-01-02"):
		return "yesterday at " + clock
	case y1 == y2:
		return t.Format("Jan 2") + " at " + clock
	}
	return t.Format("Jan 2, 2006") + " at " + clock
}
