package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EoUReDIt/markline/internal/ledger"
)

func TestReorder(t *testing.T) {
	got := reorder([]string{"Fix", "bug", "--actor", "claude", "--no-worktree", "--memory=x"}, map[string]bool{"no-worktree": true})
	want := "--actor claude --no-worktree --memory=x Fix bug"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %q, want %q", strings.Join(got, " "), want)
	}
}

func TestHelpAndVersion(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"help"}, &out); err != nil || !strings.Contains(out.String(), "start \"title\"") {
		t.Fatalf("help: %v %q", err, out.String())
	}
	out.Reset()
	if err := run([]string{"version"}, &out); err != nil || !strings.HasPrefix(out.String(), "markline dev") {
		t.Fatalf("version: %v %q", err, out.String())
	}
}

func TestStripDebug(t *testing.T) {
	t.Setenv("MARKLINE_DEBUG", "")
	got := stripDebug([]string{"list", "--debug", "--all"})
	if len(got) != 2 || got[0] != "list" || got[1] != "--all" {
		t.Fatalf("stripDebug: %v", got)
	}
	if !ledger.Debug {
		t.Fatal("--debug did not turn on debug output")
	}
	ledger.Debug = false
}

func TestDoctorEnvOutsideRepo(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	os.Chdir(dir)
	var buf bytes.Buffer
	if err := run([]string{"doctor", "--env"}, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "built with go") {
		t.Fatalf("doctor --env output:\n%s", buf.String())
	}
}

func TestSearchCommand(t *testing.T) {
	root := mcpRepo(t)
	var out bytes.Buffer
	if err := run([]string{"start", "Fix the login page", "--intent", "Button was hidden", "--no-worktree"}, &out); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "login.html"), []byte("<p>\n"), 0o644)
	gitT(t, root, "add", "login.html")
	gitT(t, root, "commit", "-q", "-m", "login")
	if err := run([]string{"sync"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"search", "hidden", "--file", "login.html"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "CHG-001") || !strings.Contains(out.String(), "files: login.html") {
		t.Fatalf("search output:\n%s", out.String())
	}
	out.Reset()
	if err := run([]string{"search", "--status", "landed"}, &out); err != nil || !strings.Contains(out.String(), "No changes match") {
		t.Fatalf("empty search: %v\n%s", err, out.String())
	}
	if err := run([]string{"search"}, &out); err == nil {
		t.Fatal("search with nothing to look for should explain itself")
	}
	out.Reset()
	if err := run([]string{"cache", "rebuild"}, &out); err != nil || !strings.Contains(out.String(), "Changes: 1 (1 active)") {
		t.Fatalf("cache rebuild: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"cache", "clear"}, &out); err != nil || !strings.Contains(out.String(), "Deleted") {
		t.Fatalf("cache clear: %v\n%s", err, out.String())
	}
}
