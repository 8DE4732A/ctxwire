#!/usr/bin/env bash
# Build into a new directory so no existing files can enter the artifact.
set -euo pipefail
platform=$1
dest=$2
case "$platform" in
  darwin-arm64) pattern='Mach-O.*arm64' ;;
  darwin-amd64) pattern='Mach-O.*x86_64' ;;
  linux-arm64) pattern='ELF.*aarch64' ;;
  linux-amd64) pattern='ELF.*x86-64' ;;
  *) exit 2 ;;
esac
mkdir "$dest"
CGO_ENABLED=0 GOOS=${platform%-*} GOARCH=${platform#*-} \
  go build -trimpath -buildvcs=false -o "$dest/ctxwire" .
cp README.md LICENSE "$dest/"
cd "$dest"
file ctxwire | grep -E "$pattern"
sha256sum ctxwire README.md LICENSE > SHA256SUMS
sha256sum --check SHA256SUMS
