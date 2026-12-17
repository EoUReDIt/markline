#!/usr/bin/env sh
# Builds Markline release files on your own machine (Linux, macOS or WSL).
# Same steps as scripts/release.ps1. Nothing is uploaded or pushed.
#
#   sh scripts/release.sh 0.1.0         # build into dist/0.1.0/
#   sh scripts/release.sh 0.1.0 --tag   # also create local tag v0.1.0
set -eu

VERSION="${1:-}"
TAG="${2:-}"
case "$VERSION" in
  [0-9]*.[0-9]*.[0-9]*) ;;
  *) echo "usage: sh scripts/release.sh <version like 0.1.0> [--tag]" >&2; exit 2 ;;
esac

cd "$(dirname "$0")/.."
command -v go >/dev/null || { echo "go is not installed; see README.md" >&2; exit 1; }
command -v git >/dev/null || { echo "git is not installed; see README.md" >&2; exit 1; }

COMMIT="$(git rev-parse --short HEAD)"
if [ -n "$(git status --porcelain)" ]; then
  echo "warning: uncommitted changes; the build will be marked -dirty" >&2
  COMMIT="$COMMIT-dirty"
fi
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

echo "==> go vet ./..."; go vet ./...
echo "==> go test ./..."; go test ./...

OUT="dist/$VERSION"
rm -rf "$OUT"; mkdir -p "$OUT"
LDFLAGS="-s -w -X main.version=$VERSION -X main.commit=$COMMIT -X main.date=$DATE"

build() {
  echo "==> building $3"
  CGO_ENABLED=0 GOOS="$1" GOARCH="$2" go build -trimpath -ldflags "$LDFLAGS" -o "$OUT/$3" ./cmd/markline
}
build windows amd64 "markline-$VERSION-windows-amd64.exe"
build windows arm64 "markline-$VERSION-windows-arm64.exe"
build linux amd64 "markline-$VERSION-linux-amd64"

if command -v sha256sum >/dev/null; then
  (cd "$OUT" && sha256sum markline-* > SHA256SUMS.txt)
else
  (cd "$OUT" && shasum -a 256 markline-* > SHA256SUMS.txt)
fi

if [ "$TAG" = "--tag" ]; then
  git tag -a "v$VERSION" -m "Markline $VERSION"
  echo "Created local tag v$VERSION. Push it with: git push origin v$VERSION"
fi

echo
echo "Done. Files are in $OUT:"
ls -1 "$OUT"
echo
echo "To publish by hand: on GitHub open Releases > Draft a new release, pick the tag,"
echo "and drag in the files above, including SHA256SUMS.txt."
