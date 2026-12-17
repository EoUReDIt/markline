package main

import (
	"bytes"
	"os"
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
