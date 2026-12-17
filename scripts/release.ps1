#Requires -Version 7.0
<#
.SYNOPSIS
  Builds Markline release files on your own PC. No GitHub Actions involved.

.DESCRIPTION
  1. Checks that Go and Git are installed.
  2. Runs go vet and go test (stops if anything fails).
  3. Builds markline.exe for Windows (x64 and ARM64) and a Linux build for WSL,
     with the version, commit and date stamped in (see `markline version`).
  4. Writes SHA256SUMS.txt so anyone can check the files weren't changed.

  Everything goes into dist\<version>\. Nothing is uploaded or pushed.

  Needs PowerShell 7 (pwsh). It stops with a clear message if it's started
  from the old Windows PowerShell 5.1 (powershell.exe).

.EXAMPLE
  pwsh -ExecutionPolicy Bypass -File scripts\release.ps1 -Version 0.1.0

.EXAMPLE
  # Also create a local Git tag v0.1.0 (you push it yourself afterwards)
  pwsh -ExecutionPolicy Bypass -File scripts\release.ps1 -Version 0.1.0 -Tag
#>
param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$')]
    [string]$Version,

    [switch]$Tag,
    [switch]$SkipTests
)

$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')

function Need($name) {
    if (-not (Get-Command $name -ErrorAction SilentlyContinue)) {
        throw "$name is not installed or not on PATH. See 'Setup on Windows' in README.md."
    }
}
Need go
Need git

$dirty = git status --porcelain
if ($dirty) {
    Write-Warning "You have uncommitted changes. The build will say so in its commit field (-dirty)."
}
$commit = (git rev-parse --short HEAD).Trim()
if ($dirty) { $commit = "$commit-dirty" }
$date = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')

if (-not $SkipTests) {
    Write-Host '==> go vet ./...'
    go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'go vet found problems.' }
    Write-Host '==> go test ./...'
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'Tests failed. Nothing was built.' }
}

$out = Join-Path 'dist' $Version
if (Test-Path $out) { Remove-Item -Recurse -Force $out }
New-Item -ItemType Directory -Force -Path $out | Out-Null

$ldflags = "-s -w -X main.version=$Version -X main.commit=$commit -X main.date=$date"
$targets = @(
    @{ GOOS = 'windows'; GOARCH = 'amd64'; Name = "markline-$Version-windows-amd64.exe" },
    @{ GOOS = 'windows'; GOARCH = 'arm64'; Name = "markline-$Version-windows-arm64.exe" },
    @{ GOOS = 'linux';   GOARCH = 'amd64'; Name = "markline-$Version-linux-amd64" }
)

# Remember the current settings so this script doesn't change your shell.
$saved = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
try {
    $env:CGO_ENABLED = '0'
    foreach ($t in $targets) {
        $env:GOOS = $t.GOOS
        $env:GOARCH = $t.GOARCH
        $file = Join-Path $out $t.Name
        Write-Host "==> building $($t.Name)"
        go build -trimpath -ldflags $ldflags -o $file ./cmd/markline
        if ($LASTEXITCODE -ne 0) { throw "Build failed for $($t.GOOS)/$($t.GOARCH)." }
    }
}
finally {
    $env:GOOS = $saved.GOOS; $env:GOARCH = $saved.GOARCH; $env:CGO_ENABLED = $saved.CGO_ENABLED
}

# Checksums in the same format as `sha256sum`, so they can be checked on any OS.
$sums = Get-ChildItem $out -File | Sort-Object Name | ForEach-Object {
    $h = (Get-FileHash -Algorithm SHA256 $_.FullName).Hash.ToLower()
    "$h  $($_.Name)"
}
$sumsPath = Join-Path (Resolve-Path $out).Path 'SHA256SUMS.txt'
[System.IO.File]::WriteAllText($sumsPath, ($sums -join "`n") + "`n")

if ($Tag) {
    git tag -a "v$Version" -m "Markline $Version"
    if ($LASTEXITCODE -ne 0) { throw "Could not create tag v$Version (does it already exist?)." }
    Write-Host "Created local tag v$Version. Push it with: git push origin v$Version"
}

Write-Host ''
Write-Host "Done. Files are in $out :"
Get-ChildItem $out | ForEach-Object { Write-Host "  $($_.Name)" }
Write-Host ''
Write-Host 'To publish by hand: on GitHub open Releases > Draft a new release, pick the tag,'
Write-Host 'and drag in the files above, including SHA256SUMS.txt.'
