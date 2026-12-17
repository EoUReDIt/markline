package ledger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findItem(items []MigrateItem, branch string) *MigrateItem {
	for i := range items {
		if items[i].Branch == branch {
			return &items[i]
		}
	}
	return nil
}

func TestTitleFromBranch(t *testing.T) {
	cases := map[string]string{
		"feature/login-timeout": "Login timeout",
		"fix-typo":              "Typo",
		"refactor_db":           "Refactor db",
		"kismet/new-ui":         "Kismet new ui",
		"wip":                   "Wip",
	}
	for in, want := range cases {
		if got := titleFromBranch(in); got != want {
			t.Errorf("titleFromBranch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMigrateWorktreesAndBranches(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	parent := filepath.Dir(root)

	// A worktree made by hand, with a commit and an uncommitted edit.
	wt := filepath.Join(parent, "demo-login")
	mustGit(t, root, "worktree", "add", "-q", "-b", "feature/login", wt)
	writeFile(t, filepath.Join(wt, "login.txt"), "login\n")
	mustGit(t, wt, "add", ".")
	mustGit(t, wt, "commit", "-q", "-m", "login")
	writeFile(t, filepath.Join(wt, "app.txt"), "hello login\n")

	// A branch with a commit and no worktree.
	mustGit(t, root, "switch", "-q", "-c", "fix-typo")
	writeFile(t, filepath.Join(root, "typo.txt"), "fixed\n")
	mustGit(t, root, "add", ".")
	mustGit(t, root, "commit", "-q", "-m", "typo")
	mustGit(t, root, "switch", "-q", "main")

	// A branch with nothing new on it.
	mustGit(t, root, "branch", "old-merged")

	// A detached worktree.
	det := filepath.Join(parent, "demo-detached")
	mustGit(t, root, "worktree", "add", "-q", "--detach", det)

	// Without --branches only worktrees are looked at.
	items, err := l.PlanMigration(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || findItem(items, "feature/login").Action != "import" || findItem(items, "fix-typo") != nil {
		t.Fatalf("plan without branches: %+v", items)
	}

	// Planning changes nothing.
	if es, _ := l.Entries(); len(es) != 0 {
		t.Fatalf("plan wrote entries: %d", len(es))
	}

	items, err = l.Migrate(true, "kismet")
	if err != nil {
		t.Fatal(err)
	}
	login, typo, old := findItem(items, "feature/login"), findItem(items, "fix-typo"), findItem(items, "old-merged")
	if login == nil || login.Action != "import" || login.ID != "CHG-001" {
		t.Fatalf("login: %+v", login)
	}
	if typo == nil || typo.Action != "import" || typo.ID != "CHG-002" {
		t.Fatalf("typo: %+v", typo)
	}
	if old == nil || old.Action != "skip" || !strings.Contains(old.Reason, "already merged") {
		t.Fatalf("old-merged: %+v", old)
	}
	var detached *MigrateItem
	for i := range items {
		if items[i].Worktree != "" && SamePath(items[i].Worktree, det) {
			detached = &items[i]
		}
	}
	if detached == nil || detached.Action != "skip" || !strings.Contains(detached.Reason, "detached") {
		t.Fatalf("detached: %+v", detached)
	}

	e, err := l.Get("CHG-001")
	if err != nil {
		t.Fatal(err)
	}
	if e.Title != "Login" || e.Branch != "feature/login" || e.Actor != "kismet" || e.Status != StatusActive {
		t.Fatalf("imported entry: %+v", e)
	}
	if !SamePath(WorktreePath(l, e), wt) {
		t.Fatalf("worktree path %s, want %s", WorktreePath(l, e), wt)
	}
	if strings.Join(e.FilesTouched, ",") != "app.txt,login.txt" {
		t.Fatalf("files touched after import: %v", e.FilesTouched)
	}

	e2, _ := l.Get("CHG-002")
	if _, err := os.Stat(WorktreePath(l, e2)); err != nil {
		t.Fatalf("worktree for branch not made: %v", err)
	}
	if strings.Join(e2.FilesTouched, ",") != "typo.txt" {
		t.Fatalf("typo files: %v", e2.FilesTouched)
	}

	// Running it again finds nothing new.
	items, err = l.Migrate(true, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Action == "import" {
			t.Fatalf("second run imported %+v", it)
		}
	}

	// An imported change goes through the normal flow and lands.
	wt2 := WorktreePath(l, e2)
	if _, _, err := l.Verify("CHG-002"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Submit("CHG-002"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Land("CHG-002", LandOptions{}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "typo.txt")); string(data) != "fixed\n" {
		t.Fatalf("imported change did not land: %q", data)
	}
	if _, err := os.Stat(wt2); !os.IsNotExist(err) {
		t.Fatalf("worktree should be removed after land")
	}
	_ = wt
}

func TestOnOffSwitch(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	if err := l.RequireOn(); err != nil {
		t.Fatalf("new repo should be on: %v", err)
	}
	if _, err := l.SetEnabled(false, "trying something"); err != nil {
		t.Fatal(err)
	}
	err := l.RequireOn()
	if err == nil || !strings.Contains(err.Error(), "trying something") || !strings.Contains(err.Error(), "markline on") {
		t.Fatalf("off error: %v", err)
	}
	// The switch is local and never shows up in git status.
	if s := mustGit(t, root, "status", "--porcelain", "--", "."); strings.Contains(s, "state.json") {
		t.Fatalf("state file is visible to git: %s", s)
	}
	if _, err := l.SetEnabled(true, ""); err != nil {
		t.Fatal(err)
	}
	if err := l.RequireOn(); err != nil {
		t.Fatal(err)
	}
	evs, _, _ := l.Events()
	if len(evs) != 2 || evs[0].Event != "turned_off" || evs[1].Event != "turned_on" {
		t.Fatalf("events: %+v", evs)
	}
}

func TestDoctorSuggestsMigrate(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	mustGit(t, root, "worktree", "add", "-q", "-b", "side", filepath.Join(filepath.Dir(root), "demo-side"))
	probs, err := l.Doctor()
	if err != nil {
		t.Fatal(err)
	}
	if len(probs) != 1 || !strings.Contains(probs[0].Fix, "markline migrate") {
		t.Fatalf("doctor: %+v", probs)
	}
}

func TestGitVersionOK(t *testing.T) {
	for v, want := range map[string]bool{"2.31.0": true, "2.43.0.windows.1": true, "2.30.9": false, "3.0": true, "1.9": false} {
		if GitVersionOK(v) != want {
			t.Errorf("GitVersionOK(%s) != %v", v, want)
		}
	}
}
