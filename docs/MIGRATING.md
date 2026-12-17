# Migrating a Git repo to Markline: a plan for AI agents

This is a step-by-step plan an AI agent (Claude Code, Codex or any other) can
follow to bring an existing Git repo under Markline. A person can follow it
too. Give your agent this file and say which repo to migrate.

Markline doesn't replace Git. It adds a `.changes/` ledger to the repo and
turns work that's already in progress (extra worktrees and unmerged branches)
into Markline changes. History stays where it is, and no branch is renamed.

## Rules for the agent

Read these before starting, and follow them the whole way through.

1. **Never rewrite or delete Git history.** No `git reset --hard`,
   `git push --force`, `git rebase`, `git branch -D`, `git clean`, or deleting
   folders. Migration only adds things.
2. **Never run the commands that only a person may run:** `markline land`,
   `markline trust approve`, `markline trust revoke` and `markline on`. They
   refuse to run without a person at a terminal anyway, so don't try to get
   around that.
3. **Never use `--force`** with any Markline or Git command.
4. **Don't push** to a remote unless the person said so in this conversation.
5. **Stop and ask the person** at every point this plan marks with
   **ASK**, and whenever something doesn't match what this plan expects.
   Don't guess.
6. **Use `--json`** whenever you read Markline output, and quote what it says
   when you report. Don't summarize from memory.
7. Set `MARKLINE_ACTOR` to your name (for example `claude`) so the ledger
   records who did the migration.

Markline's MCP server deliberately has no migrate tool, so run the
`markline` command line for every step below.

## Step 1: Check the tools

```powershell
markline version
markline doctor --env --json
git --version
```

Expected: Markline runs, and `doctor --env` reports Git 2.31 or newer with no
problems. If Git is missing or older, stop and tell the person which version
they have. Installing software on their computer is their decision.

## Step 2: Check the repo is ready

Run these in the repo's main folder:

```powershell
git status --porcelain
git branch --show-current
git worktree list --porcelain
git branch --format="%(refname:short)"
```

Expected:

- `git status --porcelain` prints nothing. If it prints files, **ASK** the
  person whether to commit them first. Don't commit or stash on your own.
- The main folder is on the base branch (usually `main` or `master`). If it's
  on another branch, **ASK** before switching, because that branch will be
  skipped while it's checked out there.

Save what you found in the report you'll give at the end (Step 9).

## Step 3: Make a backup

A bundle holds every branch and commit in one file outside the repo. It's
the safety net if anything goes wrong.

```powershell
git bundle create ..\<repo-name>-before-markline.bundle --all
git bundle verify ..\<repo-name>-before-markline.bundle
```

On Linux, macOS or WSL, use `/` instead of `\`. Expected: `verify` says the
bundle is okay. If it fails, stop.

## Step 4: Create the ledger

```powershell
markline init
```

Then open `.changes/config.yaml` and check two settings:

- `base_branch`: must be the branch that work is merged into. `init` uses
  the branch you're on.
- `worktree_dir`: where Markline puts a folder for each change. The default,
  `../<repo-name>-worktrees`, is next to the repo.

Run `markline doctor --config --json` to confirm what Markline will use.

## Step 5: Suggest checks (the person approves them)

Checks are the commands `markline verify` runs, like tests. Look at the repo
to see how it's tested (for example `go test ./...`, `npm test` or
`pytest`), and add them under `checks:` in `.changes/config.yaml`:

```yaml
checks:
  - name: test
    run: go test ./...
    required: true
```

Use only commands the repo already uses. Don't add new tools or
dependencies.

**ASK** the person to read the checks and run `markline trust approve` in
their own terminal. You can't approve them, and verify won't run commands
nobody approved. The migration can go on while you wait, because migrate
doesn't run checks.

## Step 6: Plan the migration (changes nothing)

```powershell
markline migrate --branches --json
```

Each item has `action` (`import` or `skip`) and a `reason` for skips. Sort
them into three groups for the person:

| Group | What to do |
| --- | --- |
| Will be imported | List each branch, its folder, and the `note` (how many commits it's ahead) |
| Skipped and fine | Already merged, base branch, already tracked. Nothing to do |
| Skipped and fixable | See the table below |

Fixable skips:

| Reason says | Fix (only after the person says yes) |
| --- | --- |
| detached HEAD | In that folder: `git switch -c <new-branch-name>` |
| its folder is gone | `git worktree prune` |
| checked out in your main folder | Switch the main folder to the base branch: `git switch <base>` |
| folder ... already exists | Move or rename that folder by hand, or leave the branch out |
| no shared history | Leave it out; it isn't related to the base branch |

**ASK** the person to confirm the list. Mention old experiments: every
imported branch becomes an open change, and a branch without a worktree gets
a new folder. Migrate can't leave out a single branch, so if the person
doesn't want one tracked, import it and then close it in Step 8.

After any fix, run the plan again until it matches what the person agreed.

## Step 7: Apply

```powershell
markline migrate --branches --apply --actor <your-name> --json
```

Leave out `--branches` if the person only wants existing worktrees.

Check every item marked `import` now has an `id` (like `CHG-004`). If an
item's `note` says "sync failed", report it word for word.

Running migrate a second time is safe: it finds nothing new.

## Step 8: Check the result

```powershell
markline list --json
markline doctor --json
markline status --json
```

Expected: one `active` change per imported item, and `doctor` reports no
errors. For each change, `markline show <ID>` should list its files and its
commits.

If the person doesn't want an imported change tracked, **ASK** before
closing it, then run `markline abandon <ID>` (never with `--force`). It keeps
the branch but removes that change's worktree folder, and it refuses if the
folder has uncommitted files.

Then commit the ledger on the base branch, and only the ledger:

```powershell
git add .changes
git commit -m "Add Markline ledger and import existing work"
```

Don't push unless the person said so.

## Step 9: Report to the person

Give them:

1. **The imported changes:** id, title, branch and folder for each (from
   `markline list --json`).
2. **What was skipped and why**, and anything you fixed along the way.
3. **What only they can do:** run `markline trust approve` if they haven't,
   and later land changes with `markline land <ID>` when they're ready.
4. **Where the backup is:** the `.bundle` file from Step 3.

## Undoing a migration

Migration only adds things, so undoing it removes those things. Only do this
when the person asks.

1. For each imported change, `markline abandon <ID>` closes it. Branches stay.
   For worktrees the person made before the migration, skip this step,
   because abandon would remove their folder.
2. If the ledger commit from Step 8 isn't pushed, the person can remove it
   with `git revert HEAD`, which adds a new commit that takes it out and
   keeps history.
3. If anything else went wrong, every branch and commit is still in the
   bundle from Step 3. `git clone <bundle-file> <new-folder>` restores a full
   copy.

## Coming from Git Clerk

Git Clerk was the earlier version of Markline. Its branches and worktrees
are ordinary Git, so the plan above brings them in the same way. Save points
made with Git Clerk are ordinary commits, and they show up in each change's
Commits list after Step 7.
