// Command markline is a Git-native Markdown change ledger for solo
// developers and the AI agents that work with them.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/EoUReDIt/markline/internal/ledger"
)

// Set at build time by scripts/release.ps1 or scripts/release.sh:
//
//	go build -ldflags "-X main.version=0.1.0 -X main.commit=abc123 -X main.date=2026-12-17"
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

const usage = `Markline: a Git-native Markdown change ledger.

Usage: markline <command> [options]

Set up
  init                       Create the .changes ledger in this repo
  trust                      Show which checks and hooks are approved
  trust approve              Review and approve checks and hooks (people only)
  trust revoke               Remove all approvals for this repo

Work on a change
  start "title"              Start a change on its own branch and worktree
      --intent "why"           What the change is for
      --actor NAME             Who is doing it (human, claude, codex...)
      --memory REF             Link to a note in Obsidian or Aletheia (repeatable)
      --no-worktree            Track it on the current branch instead
  sync [ID]                  Record which files the change touched
  verify [ID]                Run the approved checks and record the results
  submit [ID]                Mark a verified change ready to land
  land ID                    Merge it into the base branch (people only)
      --no-commit              Don't commit the ledger files afterwards
      --keep-branch            Don't delete the change branch
  abandon ID [--force]       Close a change without landing it

Look around
  list [--all] [--status S]  List changes (open ones by default)
  show ID                    Print a change's entry
  context [ID]               Short summary of a change for an AI agent
  log [ID]                   Show the event log
  doctor                     Look for problems and suggest fixes
  map                        Rebuild .changes/MAP.md
  version                    Print the version

Add --json to list, show, context, log, doctor and trust to get JSON.
When ID is left out, Markline uses the change whose worktree you are in.
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "markline:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, usage)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version", "--version":
		fmt.Fprintf(out, "markline %s (commit %s, built %s)\n", version, commit, date)
		return nil
	case "init":
		return cmdInit(out)
	}

	l, err := ledger.Open(".")
	if err != nil {
		return err
	}
	switch cmd {
	case "start":
		return cmdStart(l, rest, out)
	case "sync":
		return withID(l, "sync", rest, func(id string, _ bool) error {
			e, err := l.Sync(id)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s: %d files touched (+%d / -%d)\n", e.ID, len(e.FilesTouched), e.Insertions, e.Deletions)
			return nil
		})
	case "verify":
		return withID(l, "verify", rest, func(id string, _ bool) error { return cmdVerify(l, id, out) })
	case "submit":
		return withID(l, "submit", rest, func(id string, _ bool) error {
			e, warnings, err := l.Submit(id)
			if err != nil {
				return err
			}
			printWarnings(warnings)
			fmt.Fprintf(out, "%s submitted. Next: %s\n", e.ID, ledger.NextStep(e))
			return nil
		})
	case "land":
		return cmdLand(l, rest, out)
	case "abandon":
		return cmdAbandon(l, rest, out)
	case "list", "ls":
		return cmdList(l, rest, out)
	case "show":
		return withID(l, "show", rest, func(id string, asJSON bool) error {
			e, err := l.Get(id)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, e)
			}
			data, err := os.ReadFile(filepath.Join(l.Root, filepath.FromSlash(e.Path)))
			if err != nil {
				data, err = e.Render()
				if err != nil {
					return err
				}
			}
			_, err = out.Write(data)
			return err
		})
	case "context":
		return withID(l, "context", rest, func(id string, asJSON bool) error {
			c, err := l.Context(id)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, c)
			}
			fmt.Fprint(out, c.Markdown())
			return nil
		})
	case "log":
		return cmdLog(l, rest, out)
	case "doctor":
		return cmdDoctor(l, rest, out)
	case "map":
		if err := l.WriteMap(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Rebuilt .changes/MAP.md")
		return nil
	case "trust":
		return cmdTrust(l, rest, out)
	}
	return fmt.Errorf("unknown command %q (run `markline help`)", cmd)
}

func cmdInit(out io.Writer) error {
	root, created, err := ledger.Init(".")
	if err != nil {
		return err
	}
	if len(created) == 0 {
		fmt.Fprintf(out, "A ledger already exists in %s. Nothing changed.\n", root)
		return nil
	}
	fmt.Fprintf(out, "Created the Markline ledger in %s:\n", root)
	for _, c := range created {
		fmt.Fprintf(out, "  %s\n", c)
	}
	fmt.Fprint(out, `
Next:
  1. Add your checks (tests, lint) to .changes/config.yaml
  2. Run: markline trust approve
  3. Commit the ledger: git add .changes && git commit -m "Add Markline ledger"
  4. Start a change: markline start "What you're changing"
`)
	return nil
}

func cmdStart(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	intent := fs.String("intent", "", "")
	actor := fs.String("actor", "", "")
	noWT := fs.Bool("no-worktree", false, "")
	asJSON := fs.Bool("json", false, "")
	var memory multiFlag
	fs.Var(&memory, "memory", "")
	if err := fs.Parse(reorder(args, map[string]bool{"no-worktree": true, "json": true})); err != nil {
		return err
	}
	title := strings.Join(fs.Args(), " ")
	if *actor == "" {
		*actor = os.Getenv("MARKLINE_ACTOR")
	}
	e, err := l.Start(ledger.StartOptions{Title: title, Intent: *intent, Actor: *actor, NoWorktree: *noWT, MemoryRefs: memory})
	if err != nil {
		return err
	}
	if *asJSON {
		c, err := l.Context(e.ID)
		if err != nil {
			return err
		}
		return writeJSON(out, c)
	}
	fmt.Fprintf(out, "Started %s: %s\n", e.ID, e.Title)
	fmt.Fprintf(out, "  entry:    %s\n", e.Path)
	if e.Worktree != "" {
		fmt.Fprintf(out, "  branch:   %s\n  worktree: %s\n\nWork in the worktree folder, then run `markline verify %s`.\n", e.Branch, e.Worktree, e.ID)
	} else {
		fmt.Fprintf(out, "  branch:   %s (no worktree)\n\nMake your change, then run `markline verify %s`.\n", e.Branch, e.ID)
	}
	return nil
}

func cmdVerify(l *ledger.Ledger, id string, out io.Writer) error {
	e, runs, err := l.Verify(id)
	if err != nil {
		return err
	}
	for _, r := range runs {
		mark := "PASS"
		if !r.Passed {
			mark = "FAIL"
		}
		fmt.Fprintf(out, "  %s  %s (exit %d, %dms)\n", mark, r.Name, r.ExitCode, r.DurationMS)
		if !r.Passed && strings.TrimSpace(r.Output) != "" {
			for _, line := range strings.Split(strings.TrimRight(r.Output, "\n"), "\n") {
				fmt.Fprintf(out, "        %s\n", line)
			}
		}
	}
	if e.Status != ledger.StatusVerified {
		return fmt.Errorf("%s did not pass all checks; the results are in %s", e.ID, e.Path)
	}
	fmt.Fprintf(out, "%s verified. Next: %s\n", e.ID, ledger.NextStep(e))
	return nil
}

func cmdLand(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("land", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	noCommit := fs.Bool("no-commit", false, "")
	keep := fs.Bool("keep-branch", false, "")
	if err := fs.Parse(reorder(args, map[string]bool{"no-commit": true, "keep-branch": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("land needs exactly one change id, e.g. markline land CHG-001")
	}
	e, err := l.Get(fs.Arg(0))
	if err != nil {
		return err
	}
	if !isTerminal() {
		return errors.New("landing must be done by a person in a terminal, so it can't run from a script or an agent")
	}
	fmt.Fprintf(out, "%s: %s\n  %d files (+%d / -%d), branch %s -> %s\n", e.ID, e.Title, len(e.FilesTouched), e.Insertions, e.Deletions, e.Branch, e.BaseBranch)
	if !confirm(out, fmt.Sprintf("Land %s into %s?", e.ID, e.BaseBranch)) {
		fmt.Fprintln(out, "Not landed.")
		return nil
	}
	e, warnings, err := l.Land(e.ID, ledger.LandOptions{NoCommit: *noCommit, KeepBranch: *keep})
	if err != nil {
		return err
	}
	printWarnings(warnings)
	fmt.Fprintf(out, "%s landed at %s.\n", e.ID, e.LandedSHA)
	return nil
}

func cmdAbandon(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("abandon", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	force := fs.Bool("force", false, "")
	if err := fs.Parse(reorder(args, map[string]bool{"force": true})); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("abandon needs exactly one change id")
	}
	e, warnings, err := l.Abandon(fs.Arg(0), *force)
	if err != nil {
		return err
	}
	printWarnings(warnings)
	fmt.Fprintf(out, "%s abandoned.\n", e.ID)
	return nil
}

func cmdList(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	all := fs.Bool("all", false, "")
	status := fs.String("status", "", "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	entries, err := l.Entries()
	if err != nil {
		return err
	}
	var shown []*ledger.Entry
	for _, e := range entries {
		switch {
		case *status != "" && e.Status != *status:
		case *status == "" && !*all && (e.Status == ledger.StatusLanded || e.Status == ledger.StatusAbandoned):
		default:
			shown = append(shown, e)
		}
	}
	if *asJSON {
		if shown == nil {
			shown = []*ledger.Entry{}
		}
		return writeJSON(out, shown)
	}
	if len(shown) == 0 {
		fmt.Fprintln(out, "No changes to show. Start one with: markline start \"title\"")
		return nil
	}
	for _, e := range shown {
		fmt.Fprintf(out, "%-8s %-10s %-8s %3d files  %s\n", e.ID, e.Status, e.Actor, len(e.FilesTouched), e.Title)
	}
	return nil
}

func cmdLog(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(reorder(args, map[string]bool{"json": true})); err != nil {
		return err
	}
	filter := ""
	if fs.NArg() > 0 {
		id, err := ledger.NormalizeID(fs.Arg(0))
		if err != nil {
			return err
		}
		filter = id
	}
	events, _, err := l.Events()
	if err != nil {
		return err
	}
	shown := []ledger.Event{}
	for _, ev := range events {
		if filter == "" || ev.ID == filter {
			shown = append(shown, ev)
		}
	}
	if *asJSON {
		return writeJSON(out, shown)
	}
	for _, ev := range shown {
		fmt.Fprintf(out, "%s  %-8s %s\n", ev.Time, ev.ID, ev.Event)
	}
	return nil
}

func cmdDoctor(l *ledger.Ledger, args []string, out io.Writer) error {
	asJSON := len(args) > 0 && args[0] == "--json"
	probs, err := l.Doctor()
	if err != nil {
		return err
	}
	if asJSON {
		if probs == nil {
			probs = []ledger.Problem{}
		}
		return writeJSON(out, probs)
	}
	if len(probs) == 0 {
		fmt.Fprintln(out, "No problems found.")
		return nil
	}
	for _, p := range probs {
		fmt.Fprintf(out, "[%s] %s\n        fix: %s\n", p.Severity, p.Message, p.Fix)
	}
	return nil
}

func cmdTrust(l *ledger.Ledger, args []string, out io.Writer) error {
	ts, err := ledger.LoadTrust(l.Root)
	if err != nil {
		return err
	}
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	cmds := ledger.ConfiguredCommands(l.Config, ts)
	switch sub {
	case "", "--json":
		if sub == "--json" {
			if cmds == nil {
				cmds = []ledger.CommandStatus{}
			}
			return writeJSON(out, cmds)
		}
		if len(cmds) == 0 {
			fmt.Fprintln(out, "No checks or hooks are set up in .changes/config.yaml yet.")
			return nil
		}
		for _, c := range cmds {
			state := "approved"
			if !c.Trusted {
				state = "NOT approved"
			}
			fmt.Fprintf(out, "%-12s %-5s %-12s %s\n", state, c.Kind, c.Name, c.Command)
		}
		return nil
	case "approve":
		if !isTerminal() {
			return errors.New("approving commands must be done by a person in a terminal, so it can't run from a script or an agent")
		}
		changed := false
		for _, c := range cmds {
			if c.Trusted {
				continue
			}
			fmt.Fprintf(out, "\n%s %q will run:\n    %s\n  SHA-256 %s\n", c.Kind, c.Name, c.Command, c.SHA256)
			if confirm(out, "Approve this exact command?") {
				ts.Approve(c.Command)
				changed = true
			}
		}
		if !changed {
			fmt.Fprintln(out, "Nothing new approved.")
			return nil
		}
		if err := ts.Save(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Saved. Approvals are kept in .git/markline/trust.json, which is never committed.")
		return nil
	case "revoke":
		if !isTerminal() {
			return errors.New("revoking approvals must be done by a person in a terminal")
		}
		if !confirm(out, "Remove every approval for this repo?") {
			return nil
		}
		ts.Approved = map[string]ledger.TrustedCommand{}
		if err := ts.Save(); err != nil {
			return err
		}
		fmt.Fprintln(out, "All approvals removed.")
		return nil
	}
	return fmt.Errorf("unknown trust command %q (use approve or revoke)", sub)
}

// withID runs fn with the change id from the args, or with the change whose
// worktree the current folder is in.
func withID(l *ledger.Ledger, name string, args []string, fn func(id string, asJSON bool) error) error {
	asJSON := false
	var ids []string
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		} else {
			ids = append(ids, a)
		}
	}
	switch len(ids) {
	case 1:
		return fn(ids[0], asJSON)
	case 0:
		id, err := currentChange(l)
		if err != nil {
			return fmt.Errorf("%s needs a change id: %w", name, err)
		}
		return fn(id, asJSON)
	}
	return fmt.Errorf("%s takes one change id", name)
}

func currentChange(l *ledger.Ledger) (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	entries, err := l.Entries()
	if err != nil {
		return "", err
	}
	open := []*ledger.Entry{}
	for _, e := range entries {
		if e.Status == ledger.StatusLanded || e.Status == ledger.StatusAbandoned {
			continue
		}
		open = append(open, e)
		if e.Worktree != "" && ledger.SamePath(ledger.WorktreePath(l, e), wd) {
			return e.ID, nil
		}
	}
	if len(open) == 1 {
		return open[0].ID, nil
	}
	return "", errors.New("you're not inside a change's worktree and more than one change is open")
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// reorder moves flags in front of plain arguments, so
// `markline start "Fix bug" --actor claude` works as well as the other order.
func reorder(args []string, boolFlags map[string]bool) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && !boolFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		rest = append(rest, a)
	}
	return append(flags, rest...)
}

func writeJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printWarnings(ws []string) {
	for _, w := range ws {
		fmt.Fprintln(os.Stderr, "note:", w)
	}
}

var stdin = bufio.NewReader(os.Stdin)

func confirm(out io.Writer, question string) bool {
	fmt.Fprintf(out, "%s [y/N] ", question)
	line, _ := stdin.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}
