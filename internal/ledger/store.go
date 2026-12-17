package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Ledger is an open .changes folder in a repository.
type Ledger struct {
	Root   string // main working tree of the repo
	Config *Config
}

// Event is one line of the append-only .changes/events.jsonl log.
type Event struct {
	Time   string         `json:"ts"`
	ID     string         `json:"id"`
	Event  string         `json:"event"`
	Actor  string         `json:"actor,omitempty"`
	Detail map[string]any `json:"detail,omitempty"`
}

// Open finds the repo that contains dir and loads its ledger.
func Open(dir string) (*Ledger, error) {
	root, err := FindRoot(dir)
	if err != nil {
		return nil, err
	}
	cfg, err := LoadConfig(root)
	if err != nil {
		return nil, err
	}
	return &Ledger{Root: root, Config: cfg}, nil
}

func (l *Ledger) dir(parts ...string) string {
	return filepath.Join(append([]string{l.Root, LedgerDir}, parts...)...)
}

// Lock takes the ledger lock so two agents can't write at the same time.
// Call the returned function to release it.
func (l *Ledger) Lock() (func(), error) {
	path := l.dir(".lock")
	deadline := time.Now().Add(15 * time.Second)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(f, "pid %d at %s\n", os.Getpid(), now())
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		// A lock older than a minute was left by a crashed run.
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > time.Minute {
			os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("the ledger is busy (lock file %s); try again, or delete that file if no other markline is running", path)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Entries reads every change entry, sorted by id.
func (l *Ledger) Entries() ([]*Entry, error) {
	files, err := filepath.Glob(l.dir("entries", "CHG-*.md"))
	if err != nil {
		return nil, err
	}
	var out []*Entry
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		e, err := ParseEntry(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w (run `markline doctor`)", filepath.Base(f), err)
		}
		e.Path = filepath.ToSlash(filepath.Join(LedgerDir, "entries", filepath.Base(f)))
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return IDNumber(out[i].ID) < IDNumber(out[j].ID) })
	return out, nil
}

// Get finds one entry by id.
func (l *Ledger) Get(id string) (*Entry, error) {
	nid, err := NormalizeID(id)
	if err != nil {
		return nil, err
	}
	entries, err := l.Entries()
	if err != nil {
		return nil, err
	}
	var found []*Entry
	for _, e := range entries {
		if e.ID == nid {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no change named %s (see `markline list --all`)", nid)
	case 1:
		return found[0], nil
	default:
		return nil, fmt.Errorf("%s is used by %d entries; run `markline doctor`", nid, len(found))
	}
}

// Save writes an entry back to its file.
func (l *Ledger) Save(e *Entry) error {
	e.Updated = now()
	if e.Path == "" {
		e.Path = filepath.ToSlash(filepath.Join(LedgerDir, "entries", e.ID+"-"+Slug(e.Title)+".md"))
	}
	data, err := e.Render()
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(l.Root, filepath.FromSlash(e.Path)), data)
}

// NextID returns the next free change id, looking at both entries and events
// so a deleted entry's id is never reused.
func (l *Ledger) NextID() (string, error) {
	max := 0
	entries, err := l.Entries()
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if n := IDNumber(e.ID); n > max {
			max = n
		}
	}
	events, _, err := l.Events()
	if err != nil {
		return "", err
	}
	for _, ev := range events {
		if n := IDNumber(ev.ID); n > max {
			max = n
		}
	}
	return FormatID(max + 1), nil
}

// AppendEvent adds one line to events.jsonl.
func (l *Ledger) AppendEvent(ev Event) error {
	if ev.Time == "" {
		ev.Time = now()
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(l.dir("events.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// Events reads the log. Lines that don't parse are returned by number in bad.
func (l *Ledger) Events() (events []Event, bad []int, err error) {
	data, err := os.ReadFile(l.dir("events.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev Event
		if json.Unmarshal([]byte(line), &ev) != nil {
			bad = append(bad, i+1)
			continue
		}
		events = append(events, ev)
	}
	return events, bad, nil
}

// worktreeAbs turns the stored worktree path into an absolute path.
func (l *Ledger) worktreeAbs(e *Entry) string {
	if e.Worktree == "" {
		return l.Root
	}
	p := filepath.FromSlash(e.Worktree)
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Clean(filepath.Join(l.Root, p))
}

// Init creates the .changes folder in the repo containing dir.
func Init(dir string) (root string, created []string, err error) {
	root, err = FindRoot(dir)
	if err != nil {
		return "", nil, err
	}
	base, err := currentBranch(root)
	if err != nil {
		base = "main"
	}
	files := map[string]string{
		filepath.Join(LedgerDir, "config.yaml"):         defaultConfigText(base, filepath.Base(root)),
		filepath.Join(LedgerDir, "events.jsonl"):        "",
		filepath.Join(LedgerDir, ".gitignore"):          "# Local-only files Markline uses while running.\n.lock\n.cache/\n*.tmp\n",
		filepath.Join(LedgerDir, "entries", ".gitkeep"): "",
		filepath.Join(LedgerDir, "README.md"): `# .changes

This folder is a Markline change ledger. Markline writes it; please don't
edit the frontmatter of entries by hand.

- entries/CHG-*.md: one file per change (YAML frontmatter + Markdown notes)
- events.jsonl: append-only log, one JSON object per line
- MAP.md: which folders each landed change touched (generated)
- config.yaml: checks, hooks and branch settings (edit this one)
`,
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, rel := range names {
		p := filepath.Join(root, rel)
		if _, statErr := os.Stat(p); statErr == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return root, created, err
		}
		if err := os.WriteFile(p, []byte(files[rel]), 0o644); err != nil {
			return root, created, err
		}
		created = append(created, filepath.ToSlash(rel))
	}
	return root, created, nil
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// WorktreePath returns the absolute folder a change's work happens in.
func WorktreePath(l *Ledger, e *Entry) string { return l.worktreeAbs(e) }

// SamePath reports whether b is a or a folder inside a (case-insensitive on
// Windows, where paths are not case-sensitive).
func SamePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	if runtime.GOOS == "windows" {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	return a == b || strings.HasPrefix(b, a+string(filepath.Separator))
}
