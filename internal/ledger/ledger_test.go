package ledger

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newRepo makes a temporary Git repo with one commit and returns its folder.
func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")

	parent := t.TempDir()
	root := filepath.Join(parent, "demo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "init", "-q", "-b", "main")
	mustGit(t, root, "config", "core.autocrlf", "false")
	writeFile(t, filepath.Join(root, "app.txt"), "hello\n")
	mustGit(t, root, "add", ".")
	mustGit(t, root, "commit", "-q", "-m", "first")
	return root
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setupLedger runs init, adds checks, approves them and commits the ledger.
func setupLedger(t *testing.T, root string, checks string) *Ledger {
	t.Helper()
	if _, _, err := Init(root); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(root, LedgerDir, "config.yaml")
	data, _ := os.ReadFile(cfgPath)
	cfg := strings.Replace(string(data), "checks: []", checks, 1)
	writeFile(t, cfgPath, cfg)
	l, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := LoadTrust(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range l.Config.Checks {
		ts.Approve(c.Run)
	}
	if err := ts.Save(); err != nil {
		t.Fatal(err)
	}
	mustGit(t, root, "add", LedgerDir)
	mustGit(t, root, "commit", "-q", "-m", "add ledger")
	return l
}

const passingChecks = "checks:\n  - name: git\n    run: git --version\n"

func TestFullWorktreeFlow(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)

	e, err := l.Start(StartOptions{Title: "Add greeting file", Intent: "Say hi.", Actor: "claude", MemoryRefs: []string{"[[Notes/Greeting]]"}})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "CHG-001" || e.Branch != "chg/chg-001-add-greeting-file" {
		t.Fatalf("unexpected id/branch: %s %s", e.ID, e.Branch)
	}
	wt := WorktreePath(l, e)
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree not created: %v", err)
	}

	// Work happens in the worktree.
	writeFile(t, filepath.Join(wt, "greet.txt"), "hi\nthere\n")
	writeFile(t, filepath.Join(wt, "app.txt"), "hello world\n")

	e, err = l.Sync("1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(e.FilesTouched, ",") != "app.txt,greet.txt" || e.Insertions != 3 || e.Deletions != 1 {
		t.Fatalf("sync recorded %v +%d -%d", e.FilesTouched, e.Insertions, e.Deletions)
	}

	// Commit in the worktree, then verify.
	mustGit(t, wt, "add", ".")
	mustGit(t, wt, "commit", "-q", "-m", "greeting")
	e, runs, err := l.Verify("CHG-001")
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != StatusVerified || len(runs) != 1 || !runs[0].Passed {
		t.Fatalf("verify: status %s runs %+v", e.Status, runs)
	}
	if !strings.Contains(e.Body, "PASS `git`") {
		t.Fatalf("body missing check result:\n%s", e.Body)
	}

	if _, _, err := l.Submit("CHG-001"); err != nil {
		t.Fatal(err)
	}

	e, warnings, err := l.Land("CHG-001", LandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) > 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if e.Status != StatusLanded || e.LandedSHA == "" {
		t.Fatalf("land: %+v", e)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "greet.txt")); string(data) != "hi\nthere\n" {
		t.Fatalf("change was not merged into main: %q", data)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree should be removed")
	}
	if out := mustGit(t, root, "branch", "--list", e.Branch); out != "" {
		t.Fatalf("branch should be deleted, got %q", out)
	}
	if status := mustGit(t, root, "status", "--porcelain"); status != "" {
		t.Fatalf("ledger should be committed after land, status:\n%s", status)
	}
	mapText, _ := os.ReadFile(filepath.Join(root, LedgerDir, "MAP.md"))
	if !strings.Contains(string(mapText), "| `(repo root)` | CHG-001 | 1 |") {
		t.Fatalf("MAP.md:\n%s", mapText)
	}
	events, bad, _ := l.Events()
	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Event)
	}
	want := "created,synced,synced,verified,submitted,landed"
	if len(bad) > 0 || strings.Join(kinds, ",") != want {
		t.Fatalf("events = %v (bad %v), want %s", kinds, bad, want)
	}
	probs, err := l.Doctor()
	if err != nil || len(probs) != 0 {
		t.Fatalf("doctor: %v %+v", err, probs)
	}
	next, _ := l.NextID()
	if next != "CHG-002" {
		t.Fatalf("next id %s", next)
	}
}

func TestVerifyRefusesUnapprovedChecks(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	// Changing the command text un-approves it.
	cfgPath := filepath.Join(root, LedgerDir, "config.yaml")
	data, _ := os.ReadFile(cfgPath)
	writeFile(t, cfgPath, strings.Replace(string(data), "git --version", "git --version --build-options", 1))
	l, _ = Open(root)
	if _, err := l.Start(StartOptions{Title: "x"}); err != nil {
		t.Fatal(err)
	}
	_, _, err := l.Verify("1")
	var ue *UntrustedError
	if !errors.As(err, &ue) || len(ue.Commands) != 1 {
		t.Fatalf("expected UntrustedError, got %v", err)
	}
}

func TestFailingCheckAndChangeAfterVerify(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, "checks:\n  - name: bad\n    run: git not-a-real-command\n")
	e, err := l.Start(StartOptions{Title: "y", NoWorktree: true})
	if err != nil {
		t.Fatal(err)
	}
	e, runs, err := l.Verify(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != StatusActive || runs[0].Passed || runs[0].ExitCode == 0 {
		t.Fatalf("failing check should leave change active: %s %+v", e.Status, runs[0].CheckResult)
	}
	if _, _, err := l.Submit(e.ID); err == nil {
		t.Fatal("submit should refuse an unverified change")
	}

	// Now with a passing check, then edit after verify.
	root2 := newRepo(t)
	l2 := setupLedger(t, root2, passingChecks)
	e2, _ := l2.Start(StartOptions{Title: "z", NoWorktree: true})
	writeFile(t, filepath.Join(root2, "app.txt"), "changed\n")
	if _, _, err := l2.Verify(e2.ID); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root2, "app.txt"), "changed again\n")
	if _, _, err := l2.Submit(e2.ID); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("submit should notice the edit, got %v", err)
	}
}

func TestNoWorktreeLand(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, err := l.Start(StartOptions{Title: "Quick fix", NoWorktree: true})
	if err != nil {
		t.Fatal(err)
	}
	if e.Worktree != "" || e.Branch != "main" {
		t.Fatalf("unexpected %+v", e)
	}
	writeFile(t, filepath.Join(root, "app.txt"), "fixed\n")
	if _, _, err := l.Verify(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Land(e.ID, LandOptions{}); err == nil {
		t.Fatal("land should refuse uncommitted files")
	}
	mustGit(t, root, "commit", "-q", "-am", "fix")
	// Content is unchanged by the commit, so the verification still holds.
	e, _, err = l.Land(e.ID, LandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != StatusLanded {
		t.Fatalf("status %s", e.Status)
	}
}

func TestAbandonKeepsBranch(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, _ := l.Start(StartOptions{Title: "Try something"})
	writeFile(t, filepath.Join(WorktreePath(l, e), "tmp.txt"), "x\n")
	if _, _, err := l.Abandon(e.ID, false); err == nil {
		t.Fatal("abandon should refuse uncommitted work without --force")
	}
	e, _, err := l.Abandon(e.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != StatusAbandoned {
		t.Fatalf("status %s", e.Status)
	}
	if mustGit(t, root, "branch", "--list", e.Branch) == "" {
		t.Fatal("branch should be kept")
	}
}

func TestDoctorFindsDuplicatesAndMissingWorktree(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, _ := l.Start(StartOptions{Title: "One"})
	data, _ := os.ReadFile(filepath.Join(root, e.Path))
	writeFile(t, filepath.Join(root, LedgerDir, "entries", "CHG-001-copy.md"), string(data))
	os.RemoveAll(WorktreePath(l, e))
	probs, err := l.Doctor()
	if err != nil {
		t.Fatal(err)
	}
	text := ""
	for _, p := range probs {
		text += p.Message + "\n"
	}
	if !strings.Contains(text, "CHG-001 is used by 2 files") || !strings.Contains(text, "worktree folder is gone") {
		t.Fatalf("doctor output:\n%s", text)
	}
}

func TestContext(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, _ := l.Start(StartOptions{Title: "Ctx", Intent: "Explain the thing."})
	c, err := l.Context(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	md := c.Markdown()
	if c.Intent != "Explain the thing." || !strings.Contains(md, "Only a person can land") {
		t.Fatalf("context:\n%s", md)
	}
}

func TestLandRefusesLedgerEditsFromBranch(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, _ := l.Start(StartOptions{Title: "Sneaky"})
	wt := WorktreePath(l, e)
	writeFile(t, filepath.Join(wt, LedgerDir, "config.yaml"), "checks: []\n")
	mustGit(t, wt, "commit", "-q", "-am", "edit ledger")
	if _, _, err := l.Verify(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Land(e.ID, LandOptions{}); err == nil || !strings.Contains(err.Error(), "only Markline may write there") {
		t.Fatalf("land should refuse, got %v", err)
	}
}
