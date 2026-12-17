package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EoUReDIt/markline/internal/ledger"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func mcpRepo(t *testing.T) string {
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
	gitT(t, root, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(root, "app.txt"), []byte("hi\n"), 0o644)
	gitT(t, root, "add", ".")
	gitT(t, root, "commit", "-q", "-m", "first")
	if _, _, err := ledger.Init(root); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, ".changes", "config.yaml")
	data, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.Replace(string(data), "checks: []", "checks:\n  - name: git\n    run: git --version\n", 1)), 0o644)
	ts, _ := ledger.LoadTrust(root)
	ts.Approve("git --version")
	ts.Save()
	gitT(t, root, "add", ".")
	gitT(t, root, "commit", "-q", "-m", "ledger")
	old, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(old) })
	os.Chdir(root)
	return root
}

func mcpCall(t *testing.T, lines ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := serveMCP(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, "claude"); err != nil {
		t.Fatal(err)
	}
	var res []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad response %q: %v", l, err)
		}
		res = append(res, m)
	}
	return res
}

func toolText(t *testing.T, r map[string]any) (string, bool) {
	t.Helper()
	res, ok := r["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", r)
	}
	isErr, _ := res["isError"].(bool)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), isErr
}

func TestMCPFlow(t *testing.T) {
	root := mcpRepo(t)
	res := mcpCall(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"markline_start","arguments":{"title":"Add notes","intent":"Testing"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"markline_land","arguments":{}}}`,
		`not json`,
	)
	if len(res) != 5 {
		t.Fatalf("want 5 responses (notification gets none), got %d", len(res))
	}
	if v := res[0]["result"].(map[string]any)["protocolVersion"]; v != "2025-06-18" {
		t.Fatalf("protocol %v", v)
	}
	tools := res[1]["result"].(map[string]any)["tools"].([]any)
	for _, tl := range tools {
		n := tl.(map[string]any)["name"].(string)
		if strings.Contains(n, "land") || strings.Contains(n, "trust") {
			t.Fatalf("agents must not get %s", n)
		}
	}
	text, isErr := toolText(t, res[2])
	if isErr {
		t.Fatal(text)
	}
	var c ledger.AgentContext
	if err := json.Unmarshal([]byte(text), &c); err != nil || c.ID != "CHG-001" || c.Actor != "claude" {
		t.Fatalf("start: %s", text)
	}
	if res[3]["error"] == nil || res[4]["error"] == nil {
		t.Fatalf("land and junk should be errors: %v %v", res[3], res[4])
	}

	// Work in the worktree, commit, then verify and submit over MCP.
	os.WriteFile(filepath.Join(c.WorkIn, "notes.txt"), []byte("n\n"), 0o644)
	gitT(t, c.WorkIn, "add", ".")
	gitT(t, c.WorkIn, "commit", "-q", "-m", "notes")
	res = mcpCall(t,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"markline_verify","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"markline_submit","arguments":{"id":"1"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"markline_list","arguments":{}}}`,
	)
	for i, r := range res {
		if text, isErr := toolText(t, r); isErr {
			t.Fatalf("call %d failed: %s", i, text)
		}
	}
	if text, _ := toolText(t, res[2]); !strings.Contains(text, `"submitted"`) {
		t.Fatalf("list: %s", text)
	}

	// When a person turns Markline off, write tools refuse.
	l, _ := ledger.Open(root)
	l.SetEnabled(false, "pause")
	res = mcpCall(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"markline_start","arguments":{"title":"x"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"markline_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"markline_search","arguments":{"file":"notes.txt","status":"submitted"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"markline_search","arguments":{"status":"nope"}}}`)
	if text, isErr := toolText(t, res[0]); !isErr || !strings.Contains(text, "turned off") {
		t.Fatalf("start while off: %s", text)
	}
	if text, isErr := toolText(t, res[1]); isErr || !strings.Contains(text, `"on": false`) {
		t.Fatalf("status while off: %s", text)
	}
	// Search only reads, so it works while Markline is off.
	if text, isErr := toolText(t, res[2]); isErr || !strings.Contains(text, `"CHG-001"`) || !strings.Contains(text, `"notes.txt"`) {
		t.Fatalf("search: %s", text)
	}
	if text, isErr := toolText(t, res[3]); !isErr || !strings.Contains(text, "isn't one of") {
		t.Fatalf("bad search: %s", text)
	}
}
