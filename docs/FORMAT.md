# Ledger format (v1)

Everything lives in `.changes/` at the top of the repo's main working tree.

## `entries/CHG-NNN-slug.md`

One file per change: YAML frontmatter between two `---` lines, then Markdown.
Ids are `CHG-` plus at least three digits and are never reused.

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | `CHG-001` |
| `title` | string | Short title |
| `status` | string | `active`, `verified`, `submitted`, `landed` or `abandoned` |
| `actor` | string | Who did the work: `human`, `claude`, `codex`... |
| `branch` | string | The change branch (or the current branch with `--no-worktree`) |
| `base_branch` | string | Branch it lands into |
| `worktree` | string | Worktree folder relative to the repo root, forward slashes. Empty with `--no-worktree` |
| `base_sha` | string | Commit the change started from |
| `head_sha` | string | Latest commit in the worktree at the last sync |
| `files_touched` | list | Paths changed compared with `base_sha`, including new uncommitted files |
| `insertions`, `deletions` | int | Line counts (binary files count as 0) |
| `profile` | string | Optional. Which profile from `config.yaml` this change runs |
| `only_checks` | list | Optional. Check names this change runs instead of a profile (required checks are added) |
| `checks` | list | Last verify results: `name`, `command_sha256`, `exit_code`, `passed`, `ran_at`, `duration_ms` |
| `verified_fingerprint` | string | SHA-256 of the change's content at the last passing verify. Submit and land compare against it |
| `landed_sha` | string | `HEAD` of the base branch right after landing |
| `memory_refs` | list | Links to notes elsewhere (`[[Obsidian/Note]]`, Aletheia ids...) |
| `created`, `updated` | string | RFC 3339 UTC times |

Body sections: `## Intent`, `## Diff summary`, `## Commits`, `## Verification`, `## Notes`.
Markline only rewrites the text between these markers:

```
<!-- markline:diff:start --> ... <!-- markline:diff:end -->
<!-- markline:commits:start --> ... <!-- markline:commits:end -->
<!-- markline:checks:start --> ... <!-- markline:checks:end -->
```

The Commits block lists every commit between the change's base and its head
(merges left out), read from Git on each sync. A commit's note comes from a
`Markline-Note: ...` trailer in its message; `markline save --note` writes one.
An entry made before this block existed gets it just before `## Verification`.

If a marker is deleted, Markline adds a new block at the end instead of failing.

## `events.jsonl`

Append-only, one JSON object per line, so two branches that each add lines
merge cleanly:

```json
{"ts":"2026-12-17T03:08:48Z","id":"CHG-001","event":"created","actor":"claude","detail":{"branch":"chg/chg-001-add-readme"}}
```

Events: `created`, `migrated`, `synced`, `verified`, `submitted`, `landed`,
`abandoned`, `checkpoint` and `went_back` (save points), `checks_picked`, `renumbered` and `worktree_restored` (from `doctor --fix`), `hook_on_submit`, `hook_on_land`, and `turned_off` / `turned_on`
(these two use `-` as the id because they're about the whole repo).

A `migrated` entry's `detail` holds `source` (`worktree` or `branch`), `worktree`, `base_sha` and the
branch name. Imported entries use the branch as it was, so `branch` doesn't
always start with the `branch_prefix`.

## `MAP.md`

Generated on every land: for each folder, the last landed change that touched
it and how many have. Safe to delete; `markline map` rebuilds it.

## `config.yaml`

```yaml
base_branch: main
branch_prefix: chg/
worktree_dir: ../myapp-worktrees
checks:
  - name: test
    run: go test ./...
    timeout: 10m      # optional, default 10m
    required: true    # optional; runs whatever profile is picked
  - name: vet
    run: go vet ./...
profiles:             # optional named sets of checks
  quick: [vet]
default_profile: quick  # optional; without it every check runs
hooks:
  on_submit: ""
  on_land: ""
```

Checks run through `cmd.exe /c` on Windows and `sh -c` elsewhere, inside the
change's worktree.

## Local-only files

- `.changes/.lock`: held while Markline writes, ignored by Git. A lock older
  than a minute is treated as left over from a crash.
- `.git/markline/trust.json`: approved command hashes. Inside `.git`, so it is
  never committed.
- `.git/markline/state.json`: the on/off switch from `markline off` and
  `markline on`. No file means on.
- `.git/markline/cache.db`: the SQLite search cache (with `-journal` files
  while it writes). It holds copies of the entries and events only, refreshes
  itself from the files before each search, and is safe to delete
  (`markline cache clear`). Nothing reads it except `markline search`,
  `markline cache` and the MCP tool `markline_search`.
