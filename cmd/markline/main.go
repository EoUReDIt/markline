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
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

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
      --profile NAME           Run this set of checks (see profiles: in config.yaml)
      --checks a,b             Or run only these checks (required ones always run)
  sync [ID]                  Record which files the change touched
  verify [ID]                Run the approved checks and record the results
      --profile NAME / --checks a,b   Change which checks this change runs
      --all-checks             Go back to the default checks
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
  search [words]             Find changes by words, file, status or person
      --file PATH              Changes that touched this file or folder
      --status S               active, verified, submitted, landed, abandoned
                               or open (the first three)
      --actor NAME             Changes by this person or agent
      --since 2026-12-01       Changes updated on or after this day
      --limit N                At most N results (default 20)
  cache [status]             Show what the search cache holds
  cache rebuild              Build the search cache again from the files
  cache clear                Delete the search cache (it rebuilds itself)
  doctor                     Look for problems and suggest fixes
  map                        Rebuild .changes/MAP.md
  version                    Print the version

Save points, in plain English (for people new to Git)
  save ["what you did"]      Save everything you changed as a checkpoint
      --note "why"             Add a note; it shows in the change's Commits list
      --id ID                  Which change (default: the one you're in)
  checkpoints [ID]           List the checkpoints of a change
  back N [ID]                Put the files back as they were at checkpoint N
                             (0 = the start). Nothing is deleted: unsaved work
                             is saved first, and going back can be undone.

Bring in existing work
  migrate                    Show which worktrees would become changes
      --branches               Also include local branches not merged yet
      --apply                  Do it (without this nothing changes)
      --actor NAME             Who to record as the owner

For AI agents
  mcp [--repo FOLDER]        Run as an MCP server on stdin/stdout (start, sync,
                             verify, submit, context, list, search,
                             status)

Turn on and off, and diagnose
  off [--reason "why"]       Turn Markline off in this repo (reading still works)
  on                         Turn it back on (people only)
  status                     Show whether it's on, and what's open
  doctor                     Look for problems in the ledger
      --env                    Check Git, Go and this program
      --config                 Show the settings Markline is using
      --all                    All of the above
      --fix                    Repair what can be repaired safely

Add --json to list, show, context, log, search, cache, doctor, status,
migrate and trust.
Add --debug (or set MARKLINE_DEBUG=1) to print every Git command Markline runs.
When ID is left out, Markline uses the change whose worktree you are in.
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "markline:", err)
		os.Exit(1)
	}
}

// changesLedger lists the commands that write to the ledger. They refuse
// to run while Markline is turned off in a repo.
var changesLedger = map[string]bool{
	"start": true, "sync": true, "verify": true, "submit": true,
	"land": true, "abandon": true, "map": true, "save": true, "back": true,
}

func run(args []string, out io.Writer) error {
	args = stripDebug(args)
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
	case "doctor":
		return cmdDoctor(rest, out)
	case "mcp":
		return cmdMCP(rest)
	}

	l, err := ledger.Open(".")
	if err != nil {
		return err
	}
	if changesLedger[cmd] {
		if err := l.RequireOn(); err != nil {
			return err
		}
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
		return cmdVerifyArgs(l, rest, out)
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
	case "migrate":
		return cmdMigrate(l, rest, out)
	case "save":
		return cmdSave(l, rest, out)
	case "checkpoints", "history":
		return cmdCheckpoints(l, rest, out)
	case "back":
		return cmdBack(l, rest, out)
	case "on":
		return cmdOn(l, out)
	case "off":
		return cmdOff(l, rest, out)
	case "status":
		return cmdStatus(l, rest, out)
	case "search", "find":
		return cmdSearch(l, rest, out)
	case "cache":
		return cmdCache(l, rest, out)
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
	profile := fs.String("profile", "", "")
	checks := fs.String("checks", "", "")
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
	e, err := l.Start(ledger.StartOptions{Title: title, Intent: *intent, Actor: *actor, NoWorktree: *noWT, MemoryRefs: memory,
		Profile: *profile, OnlyChecks: splitList(*checks)})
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

func cmdVerifyArgs(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	profile := fs.String("profile", "", "")
	checks := fs.String("checks", "", "")
	all := fs.Bool("all-checks", false, "")
	if err := fs.Parse(reorder(args, map[string]bool{"all-checks": true})); err != nil {
		return err
	}
	return withID(l, "verify", fs.Args(), func(id string, _ bool) error {
		if *profile != "" || *checks != "" || *all {
			e, err := l.SetChecks(id, *profile, splitList(*checks))
			if err != nil {
				return err
			}
			id = e.ID
		}
		return cmdVerify(l, id, out)
	})
}

func cmdSave(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("save", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.String("id", "", "")
	note := fs.String("note", "", "")
	if err := fs.Parse(reorder(args, nil)); err != nil {
		return err
	}
	if *id == "" {
		cur, err := changeHere(l)
		if err != nil {
			return err
		}
		*id = cur
	}
	cp, err := l.SaveCheckpoint(*id, strings.Join(fs.Args(), " "), *note)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Saved checkpoint %d: %s (%s)\n", cp.N, cp.Message, plural(len(cp.Files), "file"))
	fmt.Fprintf(out, "To get back to this point later: markline back %d\n", cp.N)
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func cmdCheckpoints(l *ledger.Ledger, args []string, out io.Writer) error {
	return withID(l, "checkpoints", args, func(id string, asJSON bool) error {
		list, err := l.Checkpoints(id)
		if err != nil {
			return err
		}
		if asJSON {
			if list == nil {
				list = []ledger.Checkpoint{}
			}
			return writeJSON(out, list)
		}
		e, _ := l.Get(id)
		if len(list) == 0 {
			fmt.Fprintf(out, "%s has no checkpoints yet. Save one with: markline save \"what you did\"\n", e.ID)
			return nil
		}
		fmt.Fprintf(out, "Checkpoints for %s: %s\n\n", e.ID, e.Title)
		now := time.Now()
		for i := len(list) - 1; i >= 0; i-- {
			cp := list[i]
			fmt.Fprintf(out, "  %3d  %-22s %s (%s, +%d / -%d)\n", cp.N, ledger.PlainTime(cp.When, now), cp.Message, plural(len(cp.Files), "file"), cp.Insertions, cp.Deletions)
			if cp.Note != "" {
				fmt.Fprintf(out, "       %-22s Note: %s\n", "", cp.Note)
			}
		}
		fmt.Fprintf(out, "    0  %-22s the start of the change\n", "")
		fmt.Fprintln(out, "\nGo back to one with: markline back N")
		return nil
	})
}

func cmdBack(l *ledger.Ledger, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("which checkpoint? e.g. markline back 2 (see them with `markline checkpoints`)")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(args[0], "#"))
	if err != nil || n < 0 {
		return fmt.Errorf("%q isn't a checkpoint number; see them with `markline checkpoints`", args[0])
	}
	if len(args) == 1 {
		id, err := changeHere(l)
		if err != nil {
			return err
		}
		args = append(args, id)
	}
	return withID(l, "back", args[1:], func(id string, _ bool) error {
		cp, note, err := l.GoBack(id, n)
		if err != nil {
			return err
		}
		if note != "" {
			fmt.Fprintln(out, note)
		}
		fmt.Fprintf(out, "Done: %s. This is now checkpoint %d.\n", cp.Message, cp.N)
		fmt.Fprintf(out, "Changed your mind? markline back %d\n", cp.N-1)
		return nil
	})
}

// skippedChecks lists configured checks that this change didn't run.
func skippedChecks(l *ledger.Ledger, e *ledger.Entry) []string {
	ran := map[string]bool{}
	for _, c := range e.Checks {
		ran[c.Name] = true
	}
	var out []string
	for _, c := range l.Config.Checks {
		if !ran[c.Name] {
			out = append(out, c.Name)
		}
	}
	return out
}

// splitList turns "test, vet" into ["test", "vet"].
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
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
	var ran []string
	for _, c := range e.Checks {
		mark := "passed"
		if !c.Passed {
			mark = "FAILED"
		}
		ran = append(ran, c.Name+" "+mark)
	}
	if len(ran) == 0 {
		ran = []string{"none"}
	}
	fmt.Fprintf(out, "  checks: %s\n", strings.Join(ran, ", "))
	if skipped := skippedChecks(l, e); len(skipped) > 0 {
		fmt.Fprintf(out, "  not run for this change: %s\n", strings.Join(skipped, ", "))
	}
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

func cmdDoctor(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	env := fs.Bool("env", false, "")
	cfg := fs.Bool("config", false, "")
	all := fs.Bool("all", false, "")
	fix := fs.Bool("fix", false, "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *fix {
		return cmdDoctorFix(*asJSON, out)
	}
	ledgerChecks := *all || (!*env && !*cfg)
	if *all {
		*env, *cfg = true, true
	}

	report := map[string]any{}
	var openErr error
	var l *ledger.Ledger
	if ledgerChecks || *cfg {
		l, openErr = ledger.Open(".")
	}
	if *env {
		report["env"] = envReport()
	}
	if openErr != nil {
		if !*env {
			return openErr
		}
		report["ledger_error"] = openErr.Error()
	}
	if l != nil && *cfg {
		report["config"] = configReport(l)
	}
	if l != nil && ledgerChecks {
		probs, err := l.Doctor()
		if err != nil {
			return err
		}
		if probs == nil {
			probs = []ledger.Problem{}
		}
		report["problems"] = probs
	}

	if *asJSON {
		// Plain `doctor --json` keeps its v0.1 shape: a list of problems.
		if !*env && !*cfg {
			return writeJSON(out, report["problems"])
		}
		return writeJSON(out, report)
	}
	if e, ok := report["env"].(envInfo); ok {
		fmt.Fprintln(out, "Environment")
		fmt.Fprintf(out, "  markline   %s (commit %s, built %s)\n", e.Markline, e.Commit, e.Built)
		fmt.Fprintf(out, "  built with %s\n", e.GoVersion)
		fmt.Fprintf(out, "  system     %s/%s\n", e.OS, e.Arch)
		fmt.Fprintf(out, "  program    %s\n", e.Executable)
		fmt.Fprintf(out, "  git        %s\n", e.Git)
		for _, p := range e.Problems {
			fmt.Fprintf(out, "  [%s] %s\n        fix: %s\n", p.Severity, p.Message, p.Fix)
		}
		fmt.Fprintln(out)
	}
	if msg, ok := report["ledger_error"].(string); ok {
		fmt.Fprintf(out, "Ledger\n  not checked: %s\n", msg)
	}
	if c, ok := report["config"].(cfgInfo); ok {
		fmt.Fprintln(out, "Settings (.changes/config.yaml)")
		fmt.Fprintf(out, "  repo root      %s\n", c.Root)
		fmt.Fprintf(out, "  base branch    %s\n", c.BaseBranch)
		fmt.Fprintf(out, "  branch prefix  %s\n", c.BranchPrefix)
		fmt.Fprintf(out, "  worktree dir   %s\n", c.WorktreeDir)
		fmt.Fprintf(out, "                 (%s)\n", c.WorktreeAbs)
		if len(c.Commands) == 0 {
			fmt.Fprintln(out, "  checks/hooks   none set up yet")
		}
		for _, cmd := range c.Commands {
			mark := "approved"
			if !cmd.Trusted {
				mark = "NOT approved"
			}
			fmt.Fprintf(out, "  %-6s %-12s %s  [%s]\n", cmd.Kind, cmd.Name, cmd.Command, mark)
		}
		if len(c.Required) > 0 {
			fmt.Fprintf(out, "  always run     %s\n", strings.Join(c.Required, ", "))
		}
		names := make([]string, 0, len(c.Profiles))
		for n := range c.Profiles {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			def := ""
			if n == c.Default {
				def = " (default)"
			}
			fmt.Fprintf(out, "  profile %-6s %s%s\n", n, strings.Join(c.Profiles[n], ", "), def)
		}
		fmt.Fprintln(out)
	}
	if probs, ok := report["problems"].([]ledger.Problem); ok {
		fmt.Fprintln(out, "Ledger")
		if len(probs) == 0 {
			fmt.Fprintln(out, "  No problems found.")
		}
		for _, p := range probs {
			fmt.Fprintf(out, "  [%s] %s\n        fix: %s\n", p.Severity, p.Message, p.Fix)
		}
	}
	return nil
}

func cmdDoctorFix(asJSON bool, out io.Writer) error {
	l, err := ledger.Open(".")
	if err != nil {
		return err
	}
	if err := l.RequireOn(); err != nil {
		return err
	}
	fixes, err := l.FixProblems()
	if err != nil {
		return err
	}
	probs, err := l.Doctor()
	if err != nil {
		return err
	}
	if asJSON {
		if fixes == nil {
			fixes = []ledger.Fix{}
		}
		if probs == nil {
			probs = []ledger.Problem{}
		}
		return writeJSON(out, map[string]any{"fixes": fixes, "remaining": probs})
	}
	if len(fixes) == 0 {
		fmt.Fprintln(out, "Nothing needed fixing automatically.")
	}
	for _, f := range fixes {
		mark := "fixed"
		if !f.Done {
			mark = "not fixed"
		}
		fmt.Fprintf(out, "[%s] %s\n        %s\n", mark, f.Problem, f.Detail)
	}
	if len(probs) > 0 {
		fmt.Fprintln(out, "\nStill to do by hand:")
		for _, p := range probs {
			fmt.Fprintf(out, "  [%s] %s\n        fix: %s\n", p.Severity, p.Message, p.Fix)
		}
	}
	if len(fixes) > 0 {
		fmt.Fprintln(out, "\nThe changes are in .changes/. Look them over with `git diff`, then commit them.")
	}
	return nil
}

type envInfo struct {
	Markline   string           `json:"markline"`
	Commit     string           `json:"commit"`
	Built      string           `json:"built"`
	GoVersion  string           `json:"go_version"`
	OS         string           `json:"os"`
	Arch       string           `json:"arch"`
	Executable string           `json:"executable"`
	Git        string           `json:"git"`
	GitOK      bool             `json:"git_ok"`
	Problems   []ledger.Problem `json:"problems"`
}

func envReport() envInfo {
	e := envInfo{Markline: version, Commit: commit, Built: date, GoVersion: runtime.Version(),
		OS: runtime.GOOS, Arch: runtime.GOARCH, Problems: []ledger.Problem{}}
	if exe, err := os.Executable(); err == nil {
		e.Executable = exe
	}
	v, err := ledger.GitVersion()
	switch {
	case err != nil:
		e.Git = "not found"
		e.Problems = append(e.Problems, ledger.Problem{Severity: "error", Message: "Git was not found on PATH",
			Fix: "install it with `winget install --id Git.Git -e`, then open a new terminal"})
	case !ledger.GitVersionOK(v):
		e.Git = v + " (too old)"
		e.Problems = append(e.Problems, ledger.Problem{Severity: "error", Message: "Git " + v + " is older than 2.31",
			Fix: "update it with `winget upgrade --id Git.Git -e`"})
	default:
		e.Git, e.GitOK = v, true
	}
	return e
}

type cfgInfo struct {
	Root         string                 `json:"root"`
	BaseBranch   string                 `json:"base_branch"`
	BranchPrefix string                 `json:"branch_prefix"`
	WorktreeDir  string                 `json:"worktree_dir"`
	WorktreeAbs  string                 `json:"worktree_dir_full"`
	Commands     []ledger.CommandStatus `json:"commands"`
	Profiles     map[string][]string    `json:"profiles"`
	Default      string                 `json:"default_profile,omitempty"`
	Required     []string               `json:"required_checks"`
}

func configReport(l *ledger.Ledger) cfgInfo {
	c := cfgInfo{Root: l.Root, BaseBranch: l.Config.BaseBranch, BranchPrefix: l.Config.BranchPrefix,
		WorktreeDir: l.Config.WorktreeDir,
		WorktreeAbs: filepath.Clean(filepath.Join(l.Root, filepath.FromSlash(l.Config.WorktreeDir)))}
	ts, err := ledger.LoadTrust(l.Root)
	if err == nil {
		c.Commands = ledger.ConfiguredCommands(l.Config, ts)
	}
	if c.Commands == nil {
		c.Commands = []ledger.CommandStatus{}
	}
	c.Profiles, c.Default, c.Required = l.Config.Profiles, l.Config.DefaultProfile, []string{}
	if c.Profiles == nil {
		c.Profiles = map[string][]string{}
	}
	for _, ch := range l.Config.Checks {
		if ch.Required {
			c.Required = append(c.Required, ch.Name)
		}
	}
	return c
}

func cmdMigrate(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	apply := fs.Bool("apply", false, "")
	branches := fs.Bool("branches", false, "")
	actor := fs.String("actor", "", "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *actor == "" {
		*actor = os.Getenv("MARKLINE_ACTOR")
	}
	var items []ledger.MigrateItem
	var err error
	if *apply {
		if err := l.RequireOn(); err != nil {
			return err
		}
		items, err = l.Migrate(*branches, *actor)
	} else {
		items, err = l.PlanMigration(*branches)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		if items == nil {
			items = []ledger.MigrateItem{}
		}
		return writeJSON(out, items)
	}
	imports := 0
	for _, it := range items {
		where := it.Branch
		if it.Worktree != "" {
			where = it.Worktree
			if it.Branch != "" {
				where += " (" + it.Branch + ")"
			}
		}
		if it.Action == "import" {
			imports++
			label := "would import"
			if *apply {
				label = "imported as " + it.ID
			}
			fmt.Fprintf(out, "  + %s %s: %s\n", it.Source, where, label)
			if it.Note != "" {
				fmt.Fprintf(out, "      %s\n", it.Note)
			}
		} else {
			fmt.Fprintf(out, "  - %s %s: skipped, %s\n", it.Source, where, it.Reason)
		}
	}
	switch {
	case len(items) == 0:
		fmt.Fprintln(out, "Nothing to migrate: no extra worktrees found.")
		if !*branches {
			fmt.Fprintln(out, "Add --branches to also look at local branches.")
		}
	case imports == 0:
		fmt.Fprintln(out, "Nothing to import.")
	case !*apply:
		fmt.Fprintf(out, "\n%d to import. Nothing has changed yet; run again with --apply to do it.\n", imports)
	default:
		fmt.Fprintf(out, "\nImported %d. Run `markline list` to see them.\n", imports)
	}
	return nil
}

func cmdOn(l *ledger.Ledger, out io.Writer) error {
	st, err := ledger.LoadState(l.Root)
	if err != nil {
		return err
	}
	if st.Enabled {
		fmt.Fprintln(out, "Markline is already on in this repo.")
		return nil
	}
	if !isTerminal() {
		return errors.New("only a person at a terminal can turn Markline back on")
	}
	if _, err := l.SetEnabled(true, ""); err != nil {
		return err
	}
	fmt.Fprintln(out, "Markline is on.")
	return nil
}

func cmdOff(l *ledger.Ledger, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("off", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reason := fs.String("reason", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := ledger.LoadState(l.Root)
	if err != nil {
		return err
	}
	if !st.Enabled {
		fmt.Fprintln(out, "Markline is already off in this repo.")
		return nil
	}
	if _, err := l.SetEnabled(false, *reason); err != nil {
		return err
	}
	fmt.Fprintln(out, "Markline is off in this repo. Commands that change the ledger will refuse to run;")
	fmt.Fprintln(out, "list, show, context, log, status and doctor still work. Turn it back on with `markline on`.")
	return nil
}

type statusInfo struct {
	On        bool           `json:"on"`
	ChangedAt string         `json:"changed_at,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Root      string         `json:"root"`
	Base      string         `json:"base_branch"`
	Open      map[string]int `json:"open"`
	Landed    int            `json:"landed"`
	Abandoned int            `json:"abandoned"`
	Here      string         `json:"current_change,omitempty"`
	LastEvent *ledger.Event  `json:"last_event,omitempty"`
}

func cmdStatus(l *ledger.Ledger, args []string, out io.Writer) error {
	asJSON := len(args) > 0 && args[0] == "--json"
	st, err := ledger.LoadState(l.Root)
	if err != nil {
		return err
	}
	entries, err := l.Entries()
	if err != nil {
		return err
	}
	s := statusInfo{On: st.Enabled, Root: l.Root, Base: l.Config.BaseBranch, Open: map[string]int{}}
	if !st.Enabled {
		s.ChangedAt, s.Reason = st.ChangedAt, st.Reason
	}
	for _, e := range entries {
		switch e.Status {
		case ledger.StatusLanded:
			s.Landed++
		case ledger.StatusAbandoned:
			s.Abandoned++
		default:
			s.Open[e.Status]++
		}
	}
	if id, err := currentChange(l); err == nil {
		s.Here = id
	}
	if evs, _, err := l.Events(); err == nil && len(evs) > 0 {
		last := evs[len(evs)-1]
		s.LastEvent = &last
	}
	if asJSON {
		return writeJSON(out, s)
	}
	if s.On {
		fmt.Fprintln(out, "Markline is on.")
	} else {
		fmt.Fprintf(out, "Markline is OFF (since %s", s.ChangedAt)
		if s.Reason != "" {
			fmt.Fprintf(out, ": %s", s.Reason)
		}
		fmt.Fprintln(out, "). Turn it back on with `markline on`.")
	}
	fmt.Fprintf(out, "  repo:        %s\n  base branch: %s\n", s.Root, s.Base)
	open := 0
	var parts []string
	for _, st := range []string{ledger.StatusActive, ledger.StatusVerified, ledger.StatusSubmitted} {
		if n := s.Open[st]; n > 0 {
			open += n
			parts = append(parts, fmt.Sprintf("%d %s", n, st))
		}
	}
	if open == 0 {
		fmt.Fprintln(out, "  open:        none")
	} else {
		fmt.Fprintf(out, "  open:        %d (%s)\n", open, strings.Join(parts, ", "))
	}
	fmt.Fprintf(out, "  closed:      %d landed, %d abandoned\n", s.Landed, s.Abandoned)
	if s.Here != "" {
		fmt.Fprintf(out, "  you're in:   %s\n", s.Here)
	}
	if s.LastEvent != nil {
		fmt.Fprintf(out, "  last event:  %s %s %s\n", s.LastEvent.Time, s.LastEvent.ID, s.LastEvent.Event)
	}
	return nil
}

// stripDebug removes --debug from anywhere in the arguments and turns on
// Git command logging. MARKLINE_DEBUG=1 does the same.
func stripDebug(args []string) []string {
	if v := os.Getenv("MARKLINE_DEBUG"); v != "" && v != "0" {
		ledger.Debug = true
	}
	kept := args[:0:0]
	for _, a := range args {
		if a == "--debug" {
			ledger.Debug = true
			continue
		}
		kept = append(kept, a)
	}
	return kept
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

// changeHere finds the change whose files are in the current folder. Unlike
// currentChange it never guesses, because save and back change files and
// the person should be looking at the folder they change.
func changeHere(l *ledger.Ledger) (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	entries, err := l.Entries()
	if err != nil {
		return "", err
	}
	branch, _ := ledger.CurrentBranch(wd)
	for _, e := range entries {
		if e.Status == ledger.StatusLanded || e.Status == ledger.StatusAbandoned {
			continue
		}
		if e.Worktree != "" && ledger.SamePath(ledger.WorktreePath(l, e), wd) {
			return e.ID, nil
		}
		if e.Worktree == "" && e.Branch == branch {
			return e.ID, nil
		}
	}
	return "", errors.New("this folder isn't part of an open change. Go to the change's folder (`markline list` and `markline context ID` show where it is), or say which change with its id")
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
