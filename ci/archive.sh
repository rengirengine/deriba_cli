#!/bin/sh
# This script builds the release archive for this machine in dist/, extracts it and runs the end-to-end test
# against the extracted programs. VERSION is the version without the leading v of the tag, for example 1.0.0.
set -eu
: "${VERSION:?VERSION is not set}"

make release VERSION="$VERSION"

name=deriba-$VERSION-$(uname -s | tr '[:upper:]' '[:lower:]')
check=$(mktemp -d)
tar -C "$check" -xzf dist/"$name"-*.tar.gz
bash tests/e2e/run.sh "$check"/"$name"-*/bin/deriba
rm -rf "$check"
