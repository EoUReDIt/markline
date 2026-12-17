# Markline

Markline is a Git-native Markdown change ledger for a solo developer and the AI agents working with them.

Every change to your code gets its own Markdown file in `.changes/`, with:

- its own branch and Git worktree, so agents don't step on each other or on you
- a record of which files it touched, filled in by Markline from `git diff`
- the results of your tests and other checks, which only run after you approve each exact command (SHA-256 trust gate)
- a short summary agents can read (`markline context`)
- hooks that hand the change off to Obsidian, Aletheia or any other notes tool when it's submitted or landed

Markline only tracks *how code changes*. Long-term memory and the "why" behind decisions belong in your notes tool. A change can link to those notes with `--memory`.

It's one small `.exe` with no installer and nothing running in the background.

> Status: v0.1, the first working version. The command-line tool, the MCP server for agents and the search cache are complete and tested. A desktop window is planned (see [Roadmap](#roadmap)).

---

## Contents

- [How it works](#how-it-works)
- [Setup on Windows](#setup-on-windows)
- [Daily use](#daily-use)
- [Save points, for people new to Git](#save-points-for-people-new-to-git)
- [Check profiles](#check-profiles)
- [Bring in existing branches and worktrees](#bring-in-existing-branches-and-worktrees)
- [Searching past changes](#searching-past-changes)
- [Turning Markline off and on](#turning-markline-off-and-on)
- [Diagnosing problems](#diagnosing-problems)
- [For AI agents](#for-ai-agents) (including the MCP server)
- [Hooks: Obsidian and Aletheia handoff](#hooks-obsidian-and-aletheia-handoff)
- [Building a release by hand](#building-a-release-by-hand)
- [No CI on purpose](#no-ci-on-purpose)
- [Dependencies](#dependencies)
- [Roadmap](#roadmap)

---

## How it works

```text
your-repo/
├── .changes/                       <- the ledger, committed to Git
│   ├── config.yaml                 <- your checks, hooks and branch settings
│   ├── entries/
│   │   ├── CHG-001-add-login.md    <- one Markdown file per change
│   │   └── CHG-002-fix-timeout.md
│   ├── events.jsonl                <- append-only log, one JSON line per event
│   └── MAP.md                      <- which folders each landed change touched
└── ...your code...

your-repo-worktrees/                <- next to your repo, not inside it
└── CHG-002-fix-timeout/            <- a full checkout on branch chg/chg-002-fix-timeout
```

A change moves through these states:

```text
start -> active -> verify (all checks pass) -> verified -> submit -> submitted -> land -> landed
                     \-> a check fails: stays active                    \-> or: abandon
```

- **start** makes the entry, a branch `chg/chg-NNN-title` and a worktree folder for it.
- **sync** reads `git diff` in the worktree and writes the files touched and line counts into the entry. It never edits code.
- **verify** syncs, then runs every check in `config.yaml` inside the worktree and records pass or fail, exit codes and the last lines of output.
- **submit** marks a verified change as ready. It refuses if any file changed after the checks ran.
- **land** is for people only. It merges the branch into your base branch, removes the worktree, deletes the merged branch, updates `MAP.md` and commits the ledger files.

Each entry looks like this:

```markdown
---
id: CHG-002
title: Fix login timeout
status: verified
actor: claude
branch: chg/chg-002-fix-login-timeout
base_branch: main
worktree: ../myapp-worktrees/CHG-002-fix-login-timeout
base_sha: 3f1c...
head_sha: 9a7e...
files_touched:
  - src/auth.go
insertions: 12
deletions: 3
checks:
  - name: test
    command_sha256: 5b2e...
    exit_code: 0
    passed: true
    ...
memory_refs:
  - '[[Architecture/Auth]]'
---

# CHG-002: Fix login timeout

## Intent
...
## Diff summary
...
## Verification
...
## Notes
(yours, Markline won't touch this section)
```

Markline writes the part between `---` lines (the frontmatter) and the Diff summary and Verification blocks. The Intent and Notes sections are yours to write. The full format is in [docs/FORMAT.md](docs/FORMAT.md).

---

## Setup on Windows

Here is everything you install, what it is and where it goes. Nothing else is installed.

| Tool | Version | Why | How to install | Where it goes |
| --- | --- | --- | --- | --- |
| **Git for Windows** | 2.31 or newer (latest is fine) | Markline drives Git for branches, worktrees and diffs | `winget install --id Git.Git -e` | `C:\Program Files\Git` |
| **Go** | 1.26 or newer (built and tested with 1.27.5) | Only needed to build Markline from source | `winget install --id GoLang.Go -e` | `C:\Program Files\Go`. Downloaded libraries are cached in `%USERPROFILE%\go\pkg\mod` |
| **PowerShell 7** (`pwsh`) | 7.0 or newer | Runs the release script and the example hooks. Markline uses `pwsh`, not the older Windows PowerShell 5.1 (`powershell.exe`) | `winget install --id Microsoft.PowerShell -e` | `C:\Program Files\PowerShell\7` |

If you only want to *use* Markline, you need Git and a built `markline.exe`. You don't need Go.

Check what you have (run these in pwsh):

```powershell
git --version
go version
pwsh --version
```

All the Windows commands in this README are written for PowerShell 7 (`pwsh`). Checks and hooks in `config.yaml` start through `cmd.exe`, which is part of Windows, so to run a PowerShell script from one, write `pwsh -NoProfile -File script.ps1`.

To remove them later: `winget uninstall --id GoLang.Go -e`, `winget uninstall --id Git.Git -e` and `winget uninstall --id Microsoft.PowerShell -e`. To clear Go's download cache: `go clean -modcache`.

### Build it

```powershell
git clone https://github.com/EoUReDIt/markline
cd markline
go test ./...
go build -o markline.exe ./cmd/markline
.\markline.exe version
```

The first build downloads one library (see [Dependencies](#dependencies)) into Go's cache.

### Put it on your PATH (optional)

Copy `markline.exe` to a folder you keep for tools, for example `C:\Tools`, then add that folder to your user PATH: Start > "Edit environment variables for your account" > Path > Edit > New > `C:\Tools`. Open a new terminal afterwards.

### WSL

Inside WSL (Fedora or Ubuntu), install Go and Git with your package manager (`sudo dnf install golang git` or `sudo apt install golang git`), or use the `linux-amd64` file from a release. Use the Linux build for repos that live inside WSL, and the `.exe` for repos on your Windows drives.

---

## Daily use

```powershell
cd C:\code\myapp
markline init
```

Open `.changes\config.yaml` and add your checks, for example:

```yaml
checks:
  - name: test
    run: go test ./...
    timeout: 10m
  - name: lint
    run: npm run lint
```

Approve them. You'll see each exact command and its SHA-256 and answer y or n. If you later edit a command, it stops being approved until you approve it again.

```powershell
markline trust approve
git add .changes
git commit -m "Add Markline ledger"
```

Then for each change:

```powershell
markline start "Fix login timeout" --intent "Users get logged out after 5 minutes"
cd ..\myapp-worktrees\CHG-001-fix-login-timeout
# ...edit code, or let an agent work here...
git add -A
git commit -m "Fix login timeout"
markline verify          # runs your checks inside this worktree
markline submit          # optional: marks it ready for review
cd ..\..\myapp
markline land CHG-001    # you confirm, it merges into main
```

Other commands:

| Command | What it does |
| --- | --- |
| `markline list` | Open changes. `--all` includes landed and abandoned ones, `--status verified` filters |
| `markline show CHG-001` | Print the entry |
| `markline context CHG-001` | Short summary for an agent (`--json` for JSON) |
| `markline log [CHG-001]` | The event history |
| `markline doctor` | Finds duplicate ids, missing worktrees, broken log lines and unapproved commands, and tells you how to fix each |
| `markline abandon CHG-001` | Close without landing. Keeps the branch so nothing is lost. `--force` also discards uncommitted files in the worktree |
| `markline start "..." --no-worktree` | Track a quick change on your current branch without a separate worktree |
| `markline map` | Rebuild `.changes/MAP.md` |

When you run a command inside a change's worktree, you can leave out the id.

**Tip:** commit your work before `verify`. `land` won't merge uncommitted files, and committing after `verify` is fine because Markline compares file contents, not commit ids.

---

## Save points, for people new to Git

You don't need to know Git commands to keep your work safe inside a change. Run these in the change's folder:

```powershell
markline save "Added the login form"   # save everything you changed
markline save                          # same, with a message made from the file names
markline save "Cache the session" --note "the database was hit on every page"
markline checkpoints                   # list your save points, newest first
markline back 2                        # put the files back as they were at save point 2
markline back 0                        # back to how they were when the change started
```

`markline checkpoints` shows times in plain words, like "today at 3:04 PM":

```text
Checkpoints for CHG-003: Try a new menu

    2  today at 8:41 PM       Changed 1 file: menu.txt (1 file, +3 / -1)
    1  today at 8:35 PM       Added a menu file (1 file, +12 / -0)
                              Note: the old menu was too long on phones
    0                         the start of the change
```

### The commit list in each change

Every change's Markdown file has a **Commits** section that Markline fills in each time the change is synced, saved or verified. It lists every commit on the change, oldest first, with its time, who made it, the files with lines added and removed, and its note. A commit lists its first 10 files and then says how many more there are; Git always has the full list.

```markdown
1. `178b41e9ac` Cache the session
   - When: Dec 16, 2026 8:40 PM -07:00, by Kismet
   - Files: `src/auth/session.go` (+24 / -3)
   - Note: the database was hit on every page
```

A note is stored inside the commit itself, as a last line `Markline-Note: ...` in the commit message. So it survives a rebase, any Git tool can read it, and agents that commit with plain Git can add one the same way. `markline search` finds words in notes too.

`back` never deletes anything. If you have unsaved changes, it saves them first as their own save point. Going back is a new save point too, so `markline back` with the number before it undoes it. Under the hood each save point is an ordinary Git commit on the change's branch, so `git log` and other Git tools see them as usual.

`save` and `back` only work inside a change's folder (or a subfolder), so they never change files you aren't looking at.

---

## Check profiles

By default `verify` runs every check in `config.yaml`. To run a smaller set for some changes, add profiles:

```yaml
checks:
  - name: test
    run: go test ./...
    required: true      # always runs, whatever profile is picked
  - name: vet
    run: go vet ./...
  - name: e2e
    run: npm run e2e
    timeout: 20m
profiles:
  quick: [vet]
  full: [vet, e2e]
default_profile: full
```

- `markline start "Fix typo" --profile quick` picks a profile for that change. `--checks vet,e2e` picks checks by name instead.
- `markline verify --profile full` switches an existing change, and `--all-checks` goes back to the default. Switching after a verify means you have to verify again.
- Only the checks a change runs need to be approved.
- `land` shows which checks ran and which didn't, before it asks you.

Anyone who can run Markline, agents included, can pick a smaller profile. Mark the checks you never want skipped as `required: true`.

---

## Bring in existing branches and worktrees

If you already have work in progress in Git (from Git Clerk, by hand, or from an agent), `migrate` turns it into Markline changes. It never renames a branch or touches your code.

```powershell
markline migrate                 # show what would happen; changes nothing
markline migrate --branches      # also look at local branches without a worktree
markline migrate --branches --apply --actor human
```

- Every extra worktree that has a branch checked out becomes an `active` change. The title comes from the branch name (`feature/login-timeout` becomes "Login timeout").
- With `--branches`, every local branch that has commits not in your base branch also becomes a change, and Markline makes a worktree for it in your `worktree_dir`.
- These are skipped, with the reason shown: the base branch, branches that are already merged, worktrees in "detached HEAD" (run `git switch -c NAME` there first), folders that were deleted (run `git worktree prune`), branches checked out in your main folder, and anything already tracked.
- Running it twice is safe. The second run finds nothing new.

After that, imported changes work like any other: `sync`, `verify`, `submit`, `land`. `markline doctor` also points out worktrees Markline doesn't know about yet.

To have an AI agent do the whole migration safely, give it [docs/MIGRATING.md](docs/MIGRATING.md). It's a step-by-step plan with a backup first, a dry run, the points where the agent must stop and ask you, and how to undo it.

---

## Searching past changes

`markline search` finds changes by the words in their title and notes, by a file or folder they touched, by status or by who made them. It looks through landed and abandoned changes too, so it answers questions like "why did this file change?" or "did someone already try this?".

```powershell
markline search login timeout             # every word must appear
markline search --file src\auth           # changes that touched a file or anything in a folder
markline search --status open --actor claude
markline search crash --since 2026-12-01 --limit 5 --json
```

Search uses a small SQLite database, `.git/markline/cache.db`. It lives inside `.git`, so it is never committed and each copy of the repo builds its own. Before every search Markline checks which entry files changed and reads only those again, so results always match the Markdown files. The Markdown files are what counts: the cache only holds copies, and if it's damaged or from an older version of Markline it is thrown away and built again.

| Command | What it does |
| --- | --- |
| `markline cache` | Shows where the cache is, its size, and how many changes, files and events it holds |
| `markline cache rebuild` | Builds it again from the files |
| `markline cache clear` | Deletes it. The next search builds a new one |

Search only reads, so it works while Markline is turned off. Agents get the same search through the MCP tool `markline_search`, which is the way to connect Markline to Aletheia, Obsidian or any other tool: there's nothing specific to any one app.

---

## Turning Markline off and on

```powershell
markline off --reason "trying something by hand"
markline status
markline on
```

When Markline is off in a repo, commands that change the ledger (`start`, `sync`, `verify`, `submit`, `land`, `abandon`, `migrate --apply`, `map`) refuse to run and say how to turn it back on. Reading still works: `list`, `show`, `context`, `log`, `status` and `doctor`. Nothing else changes, and your branches and worktrees stay as they are.

The switch is stored in `.git/markline/state.json`, so it applies to this copy of the repo only and is never committed. Anyone (or any agent) can turn it off, but only a person typing in a terminal can turn it back on. Markline has no background process, so "off" is the only thing to stop.

---

## Diagnosing problems

| Command | What it shows |
| --- | --- |
| `markline status` | Whether Markline is on, the repo folder, open changes by status, the change you're in, and the last event |
| `markline doctor` | Problems in the ledger, each with a fix |
| `markline doctor --env` | This program's version and build, the Go version it was built with, your system, and whether Git is installed and new enough (2.31+). Works outside a repo too |
| `markline doctor --config` | The settings Markline is actually using, with each check and hook and whether it's approved |
| `markline doctor --all` | All three |
| `markline doctor --fix` | Repairs what's safe to repair: gives the newer of two changes that share an id the next free id, renames entry files that don't match their id, makes a deleted worktree folder again from its branch, removes merge-conflict marker lines from `events.jsonl`, and rebuilds `MAP.md`. It never deletes a branch, commit or entry and never approves a command. Review with `git diff`, then commit |
| `--debug` on any command | Prints every Git command Markline runs, the folder, how long it took and whether it worked. `MARKLINE_DEBUG=1` does the same |

Add `--json` to `status` and `doctor` to get JSON (plain `doctor --json` gives the list of problems, as before).

When you ask for help with Markline, the output of `markline doctor --all` is the most useful thing to share. It contains folder paths, so check it first.

---

## For AI agents

Give your agent these rules (they're also printed by `markline context`):

1. Start with `markline start "title" --actor claude --json` (or let a person start it) and work only in the `work_in` folder it returns.
2. Never edit files under `.changes/` by hand. Markline refuses to land a branch that changed them.
3. Run `markline sync` after edits and `markline verify` before submitting.
4. Run `markline submit` when checks pass.
5. Only a person approves commands (`markline trust approve`) and lands changes (`markline land`). Both refuse to run unless a person is typing in a terminal.

Set `MARKLINE_ACTOR=claude` (or `codex`, etc.) in the agent's environment to label its changes automatically.

### MCP server

`markline mcp` runs Markline as an [MCP](https://modelcontextprotocol.io) server, so an agent can call it directly instead of running shell commands. It talks over standard input and output, so any MCP client can use it.

Tools it offers: `markline_start`, `markline_sync`, `markline_verify`, `markline_submit`, `markline_context`, `markline_list`, `markline_search` and `markline_status`. It deliberately has no tool to land, approve commands, turn Markline on or migrate. Those stay with you at the command line. When Markline is turned off in the repo, the tools that write refuse.

Claude Code, run inside your repo:

```powershell
claude mcp add markline -e MARKLINE_ACTOR=claude -- markline mcp
```

Any other MCP client, as JSON (use your own repo folder; in JSON every `\` is written `\\`):

```json
{
  "mcpServers": {
    "markline": {
      "command": "markline",
      "args": ["mcp", "--repo", "C:\\code\\my-app"],
      "env": { "MARKLINE_ACTOR": "claude" }
    }
  }
}
```

If `markline` isn't on your PATH, put the full path to `markline.exe` in `command`.

**What the trust gate does and doesn't do:** Approvals are stored in `.git/markline/trust.json`, which is never committed, so cloning a repo never brings approvals with it. `approve` and `land` need an interactive terminal, which stops an agent that uses Markline normally. Markline isn't a sandbox. An agent with full shell access to your machine could still edit files directly, so keep using your agent's own permission settings as well.

---

## Hooks: Obsidian and Aletheia handoff

In `config.yaml`:

```yaml
hooks:
  on_submit: pwsh -NoProfile -File scripts/notify.ps1
  on_land: pwsh -NoProfile -File scripts/to-obsidian.ps1
```

Hooks need approval like checks (`markline trust approve`). Each hook runs from the repo root with a 1-minute limit and gets a JSON summary on standard input:

```json
{
  "event": "land",
  "id": "CHG-002",
  "title": "Fix login timeout",
  "status": "landed",
  "actor": "claude",
  "branch": "chg/chg-002-fix-login-timeout",
  "base_branch": "main",
  "head_sha": "9a7e...",
  "landed_sha": "c41d...",
  "files_touched": ["src/auth.go"],
  "insertions": 12,
  "deletions": 3,
  "checks_passed": true,
  "memory_refs": ["[[Architecture/Auth]]"],
  "entry_path": ".changes/entries/CHG-002-fix-login-timeout.md"
}
```

The environment variables `MARKLINE_EVENT` and `MARKLINE_ID` are also set. An example script that appends to an Obsidian daily note is in [docs/hooks.md](docs/hooks.md). If a hook fails, Markline prints a note but the change still lands.

---

## Building a release by hand

There's no automatic build. You run one script on your PC:

```powershell
pwsh -ExecutionPolicy Bypass -File scripts\release.ps1 -Version 0.1.0
```

`-ExecutionPolicy Bypass` applies to that one run only. It doesn't change your system's settings.

The script:

1. checks Go and Git are installed
2. runs `go vet` and `go test`, and stops if anything fails
3. builds `markline-0.1.0-windows-amd64.exe`, `markline-0.1.0-windows-arm64.exe` and `markline-0.1.0-linux-amd64` into `dist\0.1.0\`, with the version, commit and build date stamped in (`markline version` shows them)
4. writes `SHA256SUMS.txt`

Add `-Tag` to also create a local Git tag `v0.1.0`. It doesn't push anything. To publish, push the tag (`git push origin v0.1.0`), then on GitHub open **Releases > Draft a new release**, pick the tag and drag in the files. Making a release this way doesn't use GitHub Actions.

From WSL, `sh scripts/release.sh 0.1.0 [--tag]` does the same.

To check a download: `Get-FileHash markline-0.1.0-windows-amd64.exe` in pwsh, then compare with `SHA256SUMS.txt`.

---

## No CI on purpose

This repo has no GitHub Actions workflows (no `.github/workflows` folder), so pushing never starts a paid build. Run tests yourself with `go test ./...`, and release with the script above.

The plan is to keep the repo public while it settles, then make it private. Before making it private:

1. Check `.github/workflows` still doesn't exist (delete it if anyone added it).
2. In the repo on GitHub: **Settings > Actions > General > Actions permissions > Disable actions**.
3. Then **Settings > General > Danger Zone > Change visibility > Private**.

---

## Dependencies

Markline uses Go's standard library plus two libraries:

| Module | Version | Why |
| --- | --- | --- |
| [`go.yaml.in/yaml/v3`](https://github.com/yaml/go-yaml) | v3.0.6 | Reads and writes YAML frontmatter and `config.yaml` correctly, including tricky titles like `fix: auth`. It's maintained by the YAML organization as the continuation of `gopkg.in/yaml.v3`. |
| [`modernc.org/sqlite`](https://gitlab.com/cznic/sqlite) | v1.64.0 | SQLite (3.54.1, with full-text search) for the search cache. It's written in pure Go, so you don't need a C compiler on Windows and `CGO_ENABLED=0` builds still work. |

SQLite brings in modules of its own, which are built into the program: `modernc.org/libc` v1.80.1, `modernc.org/mathutil` v1.7.1, `modernc.org/memory` v1.12.1, `golang.org/x/sys` v0.49.0, `github.com/dustin/go-humanize` v1.1.0, `github.com/google/uuid` v1.6.0 and `github.com/remyoudompheng/bigfft`. They make `markline.exe` about 13 MB instead of about 6 MB. Run `go version -m markline.exe` to list exactly what's inside a build.

`go.sum` pins the exact checksum of every one. At runtime Markline also calls `git`, which must be on your PATH.

---

## Roadmap

Still to come:

- **Desktop window** with Wails (still Go) to browse changes and approve or land with buttons
- **Room for very large projects** (on hold until the owner says to start it; hundreds of thousands of changes, like a big online game):
  - put entries in year and month folders, like `entries/2026/12/`
  - start a new event log each month
  - give each part of a program its own repo and ledger, for example the client, the server and the tools

Markline stays a drop-in for any setup: other tools, Aletheia included, connect through the command line (with `--json`) and the MCP server, not through hooks written for one app.

Markline replaces the earlier Git Clerk idea and keeps three of its parts: plain-English messages, save points you can go back to, and the context summary for agents.

The design is inspired by the change and guardrail engine in [Clara](https://github.com/sherwinvishesh/clara), without its team planning and memory features.
