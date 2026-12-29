#!/bin/sh
# This script builds the program deriba-NAME from the folder NAME for the architecture of this Mac.
#
# Usage: contrib/macos/build-program.sh NAME OUTPUT_DIRECTORY
#
# The program is signed with SIGNING_IDENTITY, for example "Developer ID Application: Name (TEAMID)". The
# release workflow sets this variable. If it is not set, the program is signed ad hoc, which suffices on the
# Mac that built it.
set -eu
name=$1
out_directory=$2
program="$out_directory/deriba-$name"

mkdir -p "$out_directory"
xcrun swiftc -O -target "$(uname -m)-apple-macos13.0" \
  -o "$program" "$(dirname "$0")/$name/main.swift"

if [ -n "${SIGNING_IDENTITY:-}" ]; then
  # Notarization requires the hardened runtime and a timestamp.
  codesign --force --options runtime --timestamp --sign "$SIGNING_IDENTITY" "$program"
else
  codesign --force --sign - "$program"
fi
echo "built $program"
