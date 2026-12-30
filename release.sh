#!/bin/bash
# Publishes a release from main: ./release.sh v0.2.0
set -euo pipefail
cd "$(dirname "$0")"
version="${1:?use: ./release.sh v0.2.0}"
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "$version isn't like v0.2.0" >&2; exit 2; }
git fetch --quiet --tags origin main
[ -z "$(git status --porcelain)" ] || { echo "commit your changes first" >&2; exit 2; }
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || { echo "release from an up-to-date main" >&2; exit 2; }

out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
git tag "$version" # go build reads the version from it
for target in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
  CGO_ENABLED=0 GOOS="${target%/*}" GOARCH="${target#*/}" go build -trimpath -ldflags="-s -w" -o "$out/gate-${target/\//-}" . ||
    { git tag -d "$version"; exit 1; }
done
(cd "$out" && shasum -a 256 gate-* > checksums.txt)
git push --quiet origin "$version"
gh release create "$version" "$out"/* --verify-tag --generate-notes
