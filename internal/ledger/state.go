package ledger

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// State is the on/off switch for Markline in one repo on this machine.
// It lives in .git/markline/state.json, so it is never committed and each
// clone has its own. No file means Markline is on.
type State struct {
	Enabled   bool   `json:"enabled"`
	ChangedAt string `json:"changed_at,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// LocalDir is the folder for this machine's Markline files, inside the
// repo's .git folder: never committed, and shared by all its worktrees.
func LocalDir(root string) (string, error) {
	common, err := gitCommonDir(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "markline"), nil
}

func statePath(root string) (string, error) {
	dir, err := LocalDir(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "state.json"), nil
}

// LoadState reads the switch. Markline is on unless it was turned off.
func LoadState(root string) (State, error) {
	p, err := statePath(root)
	if err != nil {
		return State{}, err
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return State{Enabled: true}, nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, fmt.Errorf("%s is damaged (%v); delete it to turn Markline back on", p, err)
	}
	return s, nil
}

// SetEnabled turns Markline on or off for this repo and logs it.
func (l *Ledger) SetEnabled(on bool, reason string) (State, error) {
	p, err := statePath(l.Root)
	if err != nil {
		return State{}, err
	}
	s := State{Enabled: on, ChangedAt: now(), Reason: reason}
	data, _ := json.MarshalIndent(s, "", "  ")
	if err := writeFileAtomic(p, append(data, '\n')); err != nil {
		return State{}, err
	}
	ev := "turned_off"
	if on {
		ev = "turned_on"
	}
	detail := map[string]any{}
	if reason != "" {
		detail["reason"] = reason
	}
	return s, l.AppendEvent(Event{ID: "-", Event: ev, Detail: detail})
}

// RequireOn returns an error when Markline is turned off in this repo.
func (l *Ledger) RequireOn() error {
	s, err := LoadState(l.Root)
	if err != nil {
		return err
	}
	if s.Enabled {
		return nil
	}
	msg := "Markline is turned off in this repo"
	if s.ChangedAt != "" {
		msg += " (since " + s.ChangedAt
		if s.Reason != "" {
			msg += ": " + s.Reason
		}
		msg += ")"
	}
	return fmt.Errorf("%s. Reading still works; a person can turn it back on with `markline on`", msg)
}
