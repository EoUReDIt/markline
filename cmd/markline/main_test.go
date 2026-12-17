package main

import (
	"bytes"
	"strings"
	"testing"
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
