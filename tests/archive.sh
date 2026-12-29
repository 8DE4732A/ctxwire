#!/usr/bin/env bash
# Input is the extracted CI bundle. Validate it before restoring ZIP modes.
set -euo pipefail
version=$1
platform=$2
source_dir=$3
dest=$4
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]
[[ "$platform" =~ ^(darwin|linux)-(amd64|arm64)$ ]]
name="ctxwire-$version-$platform"
mkdir -p "$dest"
dest=$(realpath "$dest")
cd "$source_dir"
sha256sum -c SHA256SUMS
chmod 755 ctxwire
tar -czf "$dest/$name.tar.gz" ctxwire README.md LICENSE SHA256SUMS
