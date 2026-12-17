package cache

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EoUReDIt/markline/internal/ledger"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func repo(t *testing.T) *ledger.Ledger {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "test@example.invalid")
	}
	root := filepath.Join(t.TempDir(), "demo")
	os.MkdirAll(root, 0o755)
	git(t, root, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(root, "app.txt"), []byte("hi\n"), 0o644)
	git(t, root, "add", ".")
	git(t, root, "commit", "-q", "-m", "first")
	if _, _, err := ledger.Init(root); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", ".")
	git(t, root, "commit", "-q", "-m", "ledger")
	l, err := ledger.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// change starts a change in its own worktree, edits files there and syncs.
func change(t *testing.T, l *ledger.Ledger, title, intent, actor string, files map[string]string) *ledger.Entry {
	t.Helper()
	e, err := l.Start(ledger.StartOptions{Title: title, Intent: intent, Actor: actor})
	if err != nil {
		t.Fatal(err)
	}
	wt := e.Worktree
	if !filepath.IsAbs(wt) {
		wt = filepath.Join(l.Root, wt)
	}
	for name, body := range files {
		p := filepath.Join(wt, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	git(t, wt, "add", "-A")
	git(t, wt, "commit", "-q", "-m", title)
	if e, err = l.Sync(e.ID); err != nil {
		t.Fatal(err)
	}
	return e
}

func ids(rs []Result) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return strings.Join(out, ",")
}

func TestSearchAndRefresh(t *testing.T) {
	l := repo(t)
	a := change(t, l, "Fix login timeout", "Users were logged out after a minute", "claude", map[string]string{"src/auth/session.go": "package auth\n"})
	b := change(t, l, "Add dark theme", "People asked for it", "human", map[string]string{"ui/theme.css": "body{}\n", "src/auth/README.md": "x\n"})

	c, err := Open(l)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	check := func(q Query, want string) {
		t.Helper()
		rs, err := c.Search(q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		if got := ids(rs); got != want {
			t.Fatalf("%+v: got %q, want %q", q, got, want)
		}
	}
	check(Query{Text: "login"}, a.ID)
	check(Query{Text: "logged minute"}, a.ID) // words from the intent
	check(Query{Text: "login theme"}, "")     // every word must match
	check(Query{Text: `"weird* (syntax`}, "") // FTS5 syntax is taken literally, no error
	check(Query{File: "ui/theme.css"}, b.ID)
	check(Query{File: `src\auth`}, b.ID+","+a.ID) // a folder, Windows slashes
	check(Query{File: "src/au"}, "")              // not a partial name
	check(Query{Actor: "Claude"}, a.ID)
	check(Query{Status: "open", Limit: 1}, b.ID)
	check(Query{Since: "2000-01-01", Text: "theme"}, b.ID)
	if _, err := c.Search(Query{Status: "done"}); err == nil {
		t.Fatal("a bad status should be refused")
	}
	if _, err := c.Search(Query{Since: "yesterday"}); err == nil {
		t.Fatal("a bad date should be refused")
	}
	rs, _ := c.Search(Query{File: "src/auth", Text: "theme"})
	if len(rs) != 1 || len(rs[0].Matched) != 1 || rs[0].Matched[0] != "src/auth/README.md" {
		t.Fatalf("matched files: %+v", rs)
	}

	// Changes made after the cache was built show up on the next refresh.
	if _, _, err := l.Abandon(a.ID, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := c.Refresh(); err != nil {
		t.Fatal(err)
	}
	check(Query{Status: "abandoned"}, a.ID)
	st, err := c.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Entries != 2 || st.Events == 0 {
		t.Fatalf("stats: %+v", st)
	}
	events := st.Events

	// A deleted entry file drops out.
	os.Remove(filepath.Join(l.Root, ".changes", "entries", filepath.Base(rs[0].Entry)))
	if err := c.Refresh(); err != nil {
		t.Fatal(err)
	}
	check(Query{Text: "theme"}, "")

	// A rewritten event log is read again from the start.
	log := filepath.Join(l.Root, ".changes", "events.jsonl")
	data, _ := os.ReadFile(log)
	lines := strings.SplitAfter(strings.TrimRight(string(data), "\n"), "\n")
	os.WriteFile(log, []byte(strings.Join(lines[1:], "")+"\n"), 0o644)
	if err := c.Refresh(); err != nil {
		t.Fatal(err)
	}
	if st, _ = c.Stats(); st.Events != events-1 {
		t.Fatalf("events after rewrite: %d, want %d", st.Events, events-1)
	}
}

func TestCacheRebuildsWhenDamaged(t *testing.T) {
	l := repo(t)
	change(t, l, "Speed up search", "", "codex", map[string]string{"a.go": "package a\n"})
	path, err := Path(l)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.ToSlash(path), "/.git/markline/") {
		t.Fatalf("cache should live in .git, got %s", path)
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte("this is not a database"), 0o644)
	c, err := Open(l)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := c.Search(Query{Text: "speed"})
	c.Close()
	if err != nil || len(rs) != 1 {
		t.Fatalf("after damage: %v %+v", err, rs)
	}

	// An older schema is thrown away too.
	c, _ = Open(l)
	c.db.Exec("PRAGMA user_version = 0")
	c.Close()
	c, err = Open(l)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if rs, _ := c.Search(Query{Actor: "codex"}); len(rs) != 1 {
		t.Fatalf("after schema change: %+v", rs)
	}
	if out, _ := exec.Command("git", "-C", l.Root, "status", "--porcelain").Output(); strings.Contains(string(out), "cache") {
		t.Fatalf("the cache must never show up in git status: %s", out)
	}
}
