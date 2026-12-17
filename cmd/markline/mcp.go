package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/EoUReDIt/markline/internal/cache"
	"github.com/EoUReDIt/markline/internal/ledger"
)

// The MCP server speaks JSON-RPC 2.0 over standard input and output, one
// message per line, as the Model Context Protocol's stdio transport says.
// It only offers what an agent is allowed to do. Landing, approving
// commands, turning Markline on and migrating stay with a person at the CLI.

const mcpProtocol = "2025-06-18"

var mcpProtocols = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func idProp() map[string]any {
	return map[string]any{"type": "string", "description": "Change id such as CHG-004 or 4. Leave out to use the only open change."}
}

func schema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var mcpTools = []mcpTool{
	{Name: "markline_start", Description: "Start a change. Creates a branch and a separate worktree folder; do all edits for this change in the returned work_in folder.",
		InputSchema: schema(map[string]any{
			"title":   map[string]any{"type": "string", "description": "Short title, e.g. Fix login timeout"},
			"intent":  map[string]any{"type": "string", "description": "What the change is for, in a sentence or two"},
			"memory":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Links to notes (Obsidian or Aletheia)"},
			"profile": map[string]any{"type": "string", "description": "Named set of checks from config.yaml; leave out for the default"},
		}, "title")},
	{Name: "markline_sync", Description: "Record which files the change has touched so far.",
		InputSchema: schema(map[string]any{"id": idProp()})},
	{Name: "markline_verify", Description: "Run the checks a person approved for this repo and record the results. Commit your work first.",
		InputSchema: schema(map[string]any{"id": idProp(),
			"profile": map[string]any{"type": "string", "description": "Switch this change to another named set of checks first"}})},
	{Name: "markline_submit", Description: "Mark a verified change as ready for a person to land. Fails if files changed since verify.",
		InputSchema: schema(map[string]any{"id": idProp()})},
	{Name: "markline_context", Description: "Get a change's summary: where to work, files touched, check results, next step and the rules.",
		InputSchema: schema(map[string]any{"id": idProp()}), Annotations: map[string]any{"readOnlyHint": true}},
	{Name: "markline_list", Description: "List changes. Open ones by default.",
		InputSchema: schema(map[string]any{"all": map[string]any{"type": "boolean", "description": "Include landed and abandoned changes"}}),
		Annotations: map[string]any{"readOnlyHint": true}},
	{Name: "markline_search", Description: "Search all changes, including landed ones: by words in the title and notes, by a file or folder they touched, by status or by who made them. Use it to find why a file changed or whether someone already tried something.",
		InputSchema: schema(map[string]any{
			"text":   map[string]any{"type": "string", "description": "Words to look for; every word must appear"},
			"file":   map[string]any{"type": "string", "description": "A file or folder path; finds changes that touched it"},
			"status": map[string]any{"type": "string", "enum": []string{"active", "verified", "submitted", "landed", "abandoned", "open"}},
			"actor":  map[string]any{"type": "string", "description": "Who made the change"},
			"since":  map[string]any{"type": "string", "description": "Only changes updated on or after this day, like 2026-12-01"},
			"limit":  map[string]any{"type": "integer", "description": "At most this many results (default 20)"},
		}), Annotations: map[string]any{"readOnlyHint": true}},
	{Name: "markline_status", Description: "Whether Markline is on in this repo, and how many changes are open.",
		InputSchema: schema(map[string]any{}), Annotations: map[string]any{"readOnlyHint": true}},
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	repo := fs.String("repo", "", "folder of the repo to serve (default: the current folder)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *repo != "" {
		if err := os.Chdir(*repo); err != nil {
			return err
		}
	}
	if _, err := ledger.Open("."); err != nil {
		return err
	}
	actor := os.Getenv("MARKLINE_ACTOR")
	if actor == "" {
		actor = "agent"
	}
	return serveMCP(os.Stdin, os.Stdout, actor)
}

func serveMCP(in io.Reader, out io.Writer, actor string) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	w := bufio.NewWriter(out)
	send := func(r rpcResponse) error {
		r.JSONRPC = "2.0"
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		w.Write(append(data, '\n'))
		return w.Flush()
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			if err := send(rpcResponse{ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 {
			continue // a notification, such as notifications/initialized
		}
		result, rerr := handleMCP(req, actor)
		resp := rpcResponse{ID: req.ID, Result: result, Error: rerr}
		if err := send(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func handleMCP(req rpcRequest, actor string) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		v := mcpProtocol
		if mcpProtocols[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "markline", "version": version},
			"instructions":    "Markline tracks each code change in a Markdown ledger. Start a change, edit only in its work_in folder, commit, verify, then submit. A person lands it.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		text, err := callTool(p.Name, p.Arguments, actor)
		if errors.Is(err, errUnknownTool) {
			return nil, &rpcError{-32602, err.Error()}
		}
		res := map[string]any{"content": []map[string]any{{"type": "text", "text": text}}}
		if err != nil {
			res["content"] = []map[string]any{{"type": "text", "text": err.Error()}}
			res["isError"] = true
		}
		return res, nil
	}
	return nil, &rpcError{-32601, "method not found: " + req.Method}
}

var errUnknownTool = errors.New("unknown tool")

var mcpWrites = map[string]bool{"markline_start": true, "markline_sync": true, "markline_verify": true, "markline_submit": true}

func callTool(name string, raw json.RawMessage, actor string) (string, error) {
	var a struct {
		ID      string   `json:"id"`
		Title   string   `json:"title"`
		Intent  string   `json:"intent"`
		Memory  []string `json:"memory"`
		All     bool     `json:"all"`
		Profile string   `json:"profile"`
		cache.Query
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", fmt.Errorf("bad arguments: %v", err)
		}
	}
	known := name == "markline_list" || name == "markline_status" || name == "markline_search" || name == "markline_context" || mcpWrites[name]
	if !known {
		return "", fmt.Errorf("%w: %s", errUnknownTool, name)
	}
	// Open fresh each call so config and trust changes made by a person apply.
	l, err := ledger.Open(".")
	if err != nil {
		return "", err
	}
	if mcpWrites[name] {
		if err := l.RequireOn(); err != nil {
			return "", err
		}
	}
	id := a.ID
	if id == "" && name != "markline_start" && name != "markline_list" && name != "markline_status" && name != "markline_search" {
		if id, err = currentChange(l); err != nil {
			return "", errors.New("more than one change is open; pass id")
		}
	}
	toJSON := func(v any) (string, error) {
		data, err := json.MarshalIndent(v, "", "  ")
		return string(data), err
	}
	switch name {
	case "markline_start":
		e, err := l.Start(ledger.StartOptions{Title: a.Title, Intent: a.Intent, Actor: actor, MemoryRefs: a.Memory, Profile: a.Profile})
		if err != nil {
			return "", err
		}
		c, err := l.Context(e.ID)
		if err != nil {
			return "", err
		}
		return toJSON(c)
	case "markline_sync":
		e, err := l.Sync(id)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s: %d files touched (+%d / -%d): %s", e.ID, len(e.FilesTouched), e.Insertions, e.Deletions, strings.Join(e.FilesTouched, ", ")), nil
	case "markline_verify":
		if a.Profile != "" {
			if _, err := l.SetChecks(id, a.Profile, nil); err != nil {
				return "", err
			}
		}
		e, runs, err := l.Verify(id)
		if err != nil {
			return "", err
		}
		res := map[string]any{"id": e.ID, "status": e.Status, "checks": runs, "next_step": ledger.NextStep(e)}
		text, err := toJSON(res)
		if err == nil && e.Status != ledger.StatusVerified {
			return "", errors.New(text)
		}
		return text, err
	case "markline_submit":
		e, warnings, err := l.Submit(id)
		if err != nil {
			return "", err
		}
		msg := fmt.Sprintf("%s submitted. A person lands it with `markline land %s`.", e.ID, e.ID)
		if len(warnings) > 0 {
			msg += "\nNotes: " + strings.Join(warnings, "; ")
		}
		return msg, nil
	case "markline_context":
		c, err := l.Context(id)
		if err != nil {
			return "", err
		}
		return toJSON(c)
	case "markline_list":
		entries, err := l.Entries()
		if err != nil {
			return "", err
		}
		var rows []map[string]any
		for _, e := range entries {
			if !a.All && (e.Status == ledger.StatusLanded || e.Status == ledger.StatusAbandoned) {
				continue
			}
			rows = append(rows, map[string]any{"id": e.ID, "title": e.Title, "status": e.Status, "actor": e.Actor, "files": len(e.FilesTouched)})
		}
		if rows == nil {
			rows = []map[string]any{}
		}
		return toJSON(rows)
	case "markline_search":
		c, err := cache.Open(l)
		if err != nil {
			return "", err
		}
		defer c.Close()
		results, err := c.Search(a.Query)
		if err != nil {
			return "", err
		}
		if results == nil {
			results = []cache.Result{}
		}
		return toJSON(results)
	case "markline_status":
		st, err := ledger.LoadState(l.Root)
		if err != nil {
			return "", err
		}
		entries, err := l.Entries()
		if err != nil {
			return "", err
		}
		open := 0
		for _, e := range entries {
			if e.Status != ledger.StatusLanded && e.Status != ledger.StatusAbandoned {
				open++
			}
		}
		return toJSON(map[string]any{"on": st.Enabled, "reason_off": st.Reason, "root": l.Root, "base_branch": l.Config.BaseBranch, "open_changes": open})
	}
	return "", fmt.Errorf("%w: %s", errUnknownTool, name)
}
