package ledger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestDoctorFix(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, err := l.Start(StartOptions{Title: "One"})
	if err != nil {
		t.Fatal(err)
	}
	wt := WorktreePath(l, e)

	// A second change that got the same id on another branch.
	dup, _ := l.Get("CHG-001")
	dup.Title, dup.Branch, dup.Worktree = "Two", "chg/other", ""
	dup.Created = "2999-01-01T00:00:00Z"
	dup.Body = strings.Replace(dup.Body, "# CHG-001: One", "# CHG-001: Two", 1)
	data, err := dup.Render()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, LedgerDir, "entries", "CHG-001-two.md"), string(data))

	// A merge conflict left in the log, and a deleted worktree folder.
	logPath := filepath.Join(root, LedgerDir, "events.jsonl")
	old, _ := os.ReadFile(logPath)
	writeFile(t, logPath, "<<<<<<< HEAD\n"+string(old)+"=======\n>>>>>>> other\n")
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}

	fixes, err := l.FixProblems()
	if err != nil {
		t.Fatal(err)
	}
	done := 0
	for _, f := range fixes {
		if f.Done {
			done++
		}
	}
	if done != 3 {
		t.Fatalf("fixes: %+v", fixes)
	}
	two, err := l.Get("CHG-002")
	if err != nil || two.Title != "Two" || !strings.HasPrefix(two.Body, "# CHG-002: Two") {
		t.Fatalf("renumbered entry: %+v %v", two, err)
	}
	if one, _ := l.Get("CHG-001"); one == nil || one.Title != "One" {
		t.Fatalf("original lost its id: %+v", one)
	}
	if _, err := os.Stat(filepath.Join(root, LedgerDir, "entries", "CHG-001-two.md")); !os.IsNotExist(err) {
		t.Fatal("old duplicate file still there")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree not restored: %v", err)
	}
	probs, err := l.Doctor()
	if err != nil || len(probs) != 0 {
		t.Fatalf("doctor after fix: %v %+v", err, probs)
	}
	if next, _ := l.NextID(); next != "CHG-003" {
		t.Fatalf("next id %s", next)
	}
	// A second run has nothing to do.
	if fixes, _ := l.FixProblems(); len(fixes) != 0 {
		t.Fatalf("second run: %+v", fixes)
	}
}

const profileChecks = `checks:
  - name: git
    run: git --version
    required: true
  - name: ok
    run: git status --short
  - name: broken
    run: git definitely-not-a-command
profiles:
  quick: [ok]
  full: [ok, broken]
default_profile: full
`

func TestCheckProfiles(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, profileChecks)

	// The default profile includes a failing check.
	e, err := l.Start(StartOptions{Title: "Default"})
	if err != nil {
		t.Fatal(err)
	}
	if plan, _ := l.CheckPlan(e); strings.Join(plan, ",") != "git,ok,broken" {
		t.Fatalf("default plan: %v", plan)
	}
	e, runs, err := l.Verify(e.ID)
	if err != nil || e.Status != StatusActive || len(runs) != 3 {
		t.Fatalf("default verify: %v %s %d", err, e.Status, len(runs))
	}

	// Switching to quick keeps the required check and passes.
	if _, err := l.SetChecks(e.ID, "quick", nil); err != nil {
		t.Fatal(err)
	}
	e, runs, err = l.Verify(e.ID)
	if err != nil || e.Status != StatusVerified || len(runs) != 2 || runs[0].Name != "git" || runs[1].Name != "ok" {
		t.Fatalf("quick verify: %v %s %+v", err, e.Status, runs)
	}
	if !strings.Contains(e.Body, "Checks picked: profile quick") {
		t.Fatalf("body doesn't say which checks were picked:\n%s", e.Body)
	}

	// Changing the pick after verify undoes the verify.
	e, err = l.SetChecks(e.ID, "", []string{"broken"})
	if err != nil || e.Status != StatusActive || e.VerifiedHash != "" {
		t.Fatalf("set checks after verify: %v %+v", err, e)
	}

	// Bad names are refused before anything is made.
	if _, err := l.Start(StartOptions{Title: "x", Profile: "nope"}); err == nil || !strings.Contains(err.Error(), "profiles: full, quick") {
		t.Fatalf("unknown profile: %v", err)
	}
	if _, err := l.Start(StartOptions{Title: "x", OnlyChecks: []string{"lint"}}); err == nil {
		t.Fatal("unknown check accepted")
	}
	if es, _ := l.Entries(); len(es) != 1 {
		t.Fatalf("a refused start left an entry behind: %d", len(es))
	}

	// Only the picked checks need approval.
	e2, err := l.Start(StartOptions{Title: "Quick one", Profile: "quick"})
	if err != nil {
		t.Fatal(err)
	}
	ts, _ := LoadTrust(root)
	ts.Revoke("git definitely-not-a-command")
	ts.Save()
	if _, _, err := l.Verify(e2.ID); err != nil {
		t.Fatalf("an unapproved check outside the profile blocked verify: %v", err)
	}
}

func TestConfigRejectsBadProfiles(t *testing.T) {
	root := newRepo(t)
	setupLedger(t, root, passingChecks)
	cfg := filepath.Join(root, LedgerDir, "config.yaml")
	data, _ := os.ReadFile(cfg)
	writeFile(t, cfg, string(data)+"profiles:\n  quick: [lint]\n")
	if _, err := Open(root); err == nil || !strings.Contains(err.Error(), `"lint"`) {
		t.Fatalf("bad profile accepted: %v", err)
	}
}

func TestCheckpoints(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, err := l.Start(StartOptions{Title: "Try things"})
	if err != nil {
		t.Fatal(err)
	}
	wt := WorktreePath(l, e)

	if _, err := l.SaveCheckpoint(e.ID, "", ""); err == nil || !strings.Contains(err.Error(), "nothing new to save") {
		t.Fatalf("empty save: %v", err)
	}
	writeFile(t, filepath.Join(wt, "a.txt"), "one\n")
	cp1, err := l.SaveCheckpoint(e.ID, "", "")
	if err != nil || cp1.N != 1 || cp1.Message != "Changed 1 file: a.txt" {
		t.Fatalf("first save: %v %+v", err, cp1)
	}
	writeFile(t, filepath.Join(wt, "a.txt"), "two\n")
	writeFile(t, filepath.Join(wt, "b.txt"), "new\n")
	if err := os.Remove(filepath.Join(wt, "app.txt")); err != nil {
		t.Fatal(err)
	}
	cp2, err := l.SaveCheckpoint(e.ID, "Second try", "Trying the other fix")
	if err != nil || cp2.N != 2 || len(cp2.Files) != 3 {
		t.Fatalf("second save: %v %+v", err, cp2)
	}

	// Unsaved work, then go back to checkpoint 1.
	writeFile(t, filepath.Join(wt, "c.txt"), "unsaved\n")
	cp, note, err := l.GoBack(e.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if note == "" || cp.N != 4 || !strings.HasPrefix(cp.Message, "Went back to checkpoint 1") {
		t.Fatalf("go back: %+v %q", cp, note)
	}
	if data, _ := os.ReadFile(filepath.Join(wt, "a.txt")); string(data) != "one\n" {
		t.Fatalf("a.txt = %q", data)
	}
	for _, gone := range []string{"b.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(wt, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s should be gone after going back", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(wt, "app.txt")); err != nil {
		t.Fatal("app.txt should be back")
	}

	// Nothing was lost: going back to checkpoint 3 brings the unsaved file back.
	list, _ := l.Checkpoints(e.ID)
	if len(list) != 4 || !strings.HasPrefix(list[2].Message, "Unsaved work before") {
		t.Fatalf("list: %+v", list)
	}
	if _, _, err := l.GoBack(e.ID, 3); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(wt, "c.txt")); string(data) != "unsaved\n" {
		t.Fatalf("c.txt = %q", data)
	}
	if _, _, err := l.GoBack(e.ID, 3); err == nil || !strings.Contains(err.Error(), "already match") {
		t.Fatalf("second go back: %v", err)
	}
	if _, _, err := l.GoBack(e.ID, 9); err == nil {
		t.Fatal("checkpoint 9 accepted")
	}

	// Going back to the start leaves only the original files, and the change still lands cleanly.
	if _, _, err := l.GoBack(e.ID, 0); err != nil {
		t.Fatal(err)
	}
	e, _ = l.Get(e.ID)
	if len(e.FilesTouched) != 0 {
		t.Fatalf("files after going back to start: %v", e.FilesTouched)
	}
}

func TestPlainTime(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 30, 0, 0, time.UTC)
	cases := map[string]string{
		"2026-12-16T20:29:40Z": "just now",
		"2026-12-16T20:25:00Z": "5 minutes ago",
		"2026-12-16T09:05:00Z": "today at 9:05 AM",
		"2026-12-15T21:10:00Z": "yesterday at 9:10 PM",
		"2026-12-03T08:00:00Z": "Dec 3 at 8:00 AM",
		"2025-12-03T08:00:00Z": "Dec 3, 2025 at 8:00 AM",
	}
	for in, want := range cases {
		if got := PlainTime(in, now); got != want {
			t.Errorf("PlainTime(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestCommitList(t *testing.T) {
	root := newRepo(t)
	l := setupLedger(t, root, passingChecks)
	e, err := l.Start(StartOptions{Title: "Commit list"})
	if err != nil {
		t.Fatal(err)
	}
	wt := WorktreePath(l, e)

	// No commits yet.
	if e, err = l.Sync(e.ID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.Body, "## Commits") || !strings.Contains(e.Body, "No commits yet") {
		t.Fatalf("new entry body:\n%s", e.Body)
	}

	// One commit through save --note, one made with plain Git and a trailer.
	writeFile(t, filepath.Join(wt, "a.txt"), "one\ntwo\n")
	if _, err := l.SaveCheckpoint(e.ID, "Add a", "first\n  try,  on two lines"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		writeFile(t, filepath.Join(wt, "many", fmt.Sprintf("f%02d.txt", i)), "x\n")
	}
	writeFile(t, filepath.Join(wt, "bin", "pic.bin"), "\x00\x01")
	mustGit(t, wt, "add", "-A")
	mustGit(t, wt, "commit", "-q", "-m", "Add many files", "-m", "Some details.\n\nMarkline-Note: agent did this")
	if e, err = l.Sync(e.ID); err != nil {
		t.Fatal(err)
	}
	cps, err := l.Checkpoints(e.ID)
	if err != nil || len(cps) != 2 {
		t.Fatalf("checkpoints: %v %+v", err, cps)
	}
	if cps[0].Note != "first try, on two lines" || cps[0].Insertions != 2 || cps[0].Author != "Test" {
		t.Fatalf("first: %+v", cps[0])
	}
	if cps[1].Note != "agent did this" || len(cps[1].Files) != 13 {
		t.Fatalf("second: %+v", cps[1])
	}
	for _, want := range []string{
		"_2 commits since the change started, oldest first._",
		"1. `" + short(cps[0].SHA) + "` Add a",
		"   - Files: `a.txt` (+2 / -0)",
		"   - Note: first try, on two lines",
		"   - Note: agent did this",
		"`bin/pic.bin` (binary)",
		"and 3 more",
	} {
		if !strings.Contains(e.Body, want) {
			t.Fatalf("missing %q in:\n%s", want, e.Body)
		}
	}
	if strings.Index(e.Body, "## Commits") > strings.Index(e.Body, "## Verification") {
		t.Fatal("Commits should come before Verification")
	}

	// An entry from an older version, with no Commits block, gets one
	// before Verification.
	e.Body = replaceBlock(e.Body, commitStart, commitEnd, "", "Commits")
	e.Body = strings.Replace(e.Body, "## Commits\n\n"+commitStart+"\n\n"+commitEnd+"\n\n", "", 1)
	if strings.Contains(e.Body, commitStart) {
		t.Fatalf("test setup failed:\n%s", e.Body)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	if e, err = l.Sync(e.ID); err != nil {
		t.Fatal(err)
	}
	if strings.Count(e.Body, "## Commits") != 1 || strings.Index(e.Body, "## Commits") > strings.Index(e.Body, "## Verification") {
		t.Fatalf("older entry not upgraded well:\n%s", e.Body)
	}
}
