package ledger

import (
	"strings"
	"testing"
)

func TestEntryRoundTrip(t *testing.T) {
	e := &Entry{
		ID: "CHG-007", Title: "fix: auth: yes/no", Status: StatusActive, Actor: "human",
		BaseBranch: "main", BaseSHA: "abc", HeadSHA: "abc", Created: "2026-12-17T00:00:00Z",
		FilesTouched: []string{"a.go", "dir/b: c.go"},
	}
	e.Body = newBody(e.ID, e.Title, "")
	data, err := e.Render()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseEntry(data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if got.Title != e.Title || got.FilesTouched[1] != "dir/b: c.go" || got.Body != e.Body {
		t.Fatalf("round trip changed the entry:\n%s", data)
	}
}

func TestParseEntryCRLF(t *testing.T) {
	text := "---\r\nid: CHG-002\r\ntitle: x\r\nstatus: active\r\n---\r\n\r\n# Body\r\n"
	e, err := ParseEntry([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "CHG-002" || e.Body != "# Body\n" {
		t.Fatalf("got %+v", e)
	}
}

func TestParseEntryErrors(t *testing.T) {
	for _, bad := range []string{"no frontmatter", "---\nid: CHG-1\n", "---\nid: X-1\n---\n", "---\nid: [\n---\n"} {
		if _, err := ParseEntry([]byte(bad)); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestNormalizeID(t *testing.T) {
	cases := map[string]string{"1": "CHG-001", "012": "CHG-012", "chg-3": "CHG-003", "CHG-1234": "CHG-1234"}
	for in, want := range cases {
		got, err := NormalizeID(in)
		if err != nil || got != want {
			t.Errorf("NormalizeID(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "0", "abc", "1x", "-2"} {
		if _, err := NormalizeID(bad); err == nil {
			t.Errorf("NormalizeID(%q) should fail", bad)
		}
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Fix Login Timeout!":      "fix-login-timeout",
		"   ":                     "change",
		"Ünïcode & stuff":         "n-code-stuff",
		strings.Repeat("ab ", 30): "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-a",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReplaceBlock(t *testing.T) {
	body := "a\n" + diffStart + "\nold\n" + diffEnd + "\nb\n"
	got := replaceBlock(body, diffStart, diffEnd, "new", "Diff summary")
	if !strings.Contains(got, "\nnew\n") || strings.Contains(got, "old") || !strings.HasSuffix(got, "\nb\n") {
		t.Fatalf("got %q", got)
	}
	// Markers missing: the block is added at the end.
	got = replaceBlock("just text", diffStart, diffEnd, "new", "Diff summary")
	if !strings.Contains(got, "## Diff summary") || !strings.Contains(got, diffStart+"\nnew\n"+diffEnd) {
		t.Fatalf("got %q", got)
	}
}

func TestCommandHashChangesWithText(t *testing.T) {
	if CommandHash("go test ./...") == CommandHash("go test ./... ") {
		t.Fatal("a changed command must have a different hash")
	}
}
