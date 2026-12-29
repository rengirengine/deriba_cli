#!/bin/sh
# This script installs golangci-lint in /usr/local/bin for the job "checks" of test.yml, which runs on amd64.
# The version is pinned, because a newer release can report findings in unchanged code.
set -eu
version=2.16.0
name="golangci-lint-$version-linux-amd64"

archive=$(mktemp)
curl -fsSL -o "$archive" "https://github.com/golangci/golangci-lint/releases/download/v$version/$name.tar.gz"
tar -C /usr/local/bin --strip-components=1 -xzf "$archive" "$name/golangci-lint"
rm -f "$archive"
golangci-lint version
