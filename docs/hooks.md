# Hook examples

Hooks get the change summary as JSON on standard input (see the README).

## Append landed changes to an Obsidian daily note (PowerShell)

Save as `scripts/to-obsidian.ps1` in your project and set your vault folder:

```powershell
# Reads Markline's JSON from stdin and appends one line to today's daily note.
$vault = $env:OBSIDIAN_VAULT          # e.g. C:\Users\you\Documents\Vault
if (-not $vault) { Write-Error 'Set OBSIDIAN_VAULT first'; exit 1 }
$change = [Console]::In.ReadToEnd() | ConvertFrom-Json
$note = Join-Path $vault ("Daily\" + (Get-Date -Format 'yyyy-MM-dd') + '.md')
New-Item -ItemType Directory -Force -Path (Split-Path $note) | Out-Null
$files = ($change.files_touched -join ', ')
$refs = ($change.memory_refs -join ' ')
Add-Content -Path $note -Value "- Landed $($change.id): $($change.title) ($files) $refs"
```

Then in `.changes/config.yaml`:

```yaml
hooks:
  on_land: powershell -NoProfile -ExecutionPolicy Bypass -File scripts/to-obsidian.ps1
```

and approve it with `markline trust approve`.

## Any other tool

A hook is any command. It runs from the repo root, has one minute, and gets
`MARKLINE_EVENT` (`on_submit` or `on_land`) and `MARKLINE_ID` as environment
variables. Use it to call a memory tool's CLI, post to a local API, or write a
file your notes app watches.
