#!/bin/sh
# This script builds DeribaNotifier.app for the architecture of this Mac. The first argument is the output
# directory. The second argument is the version for Info.plist.
#
# The app is signed with SIGNING_IDENTITY, for example "Developer ID Application: Name (TEAMID)". The release
# workflow sets this variable. If it is not set, the app is signed ad hoc, which suffices on the Mac that
# built it.
set -eu
out_directory=$1
version=${2:-0.9.0-dev}
source_directory=$(cd "$(dirname "$0")" && pwd)
app="$out_directory/DeribaNotifier.app"

rm -rf "$app"
mkdir -p "$app/Contents/MacOS"
sed "s/VERSION/$version/g" "$source_directory/Info.plist" > "$app/Contents/Info.plist"
xcrun swiftc -O -target "$(uname -m)-apple-macos13.0" \
  -o "$app/Contents/MacOS/deriba-notifier" "$source_directory/"*.swift

if [ -n "${SIGNING_IDENTITY:-}" ]; then
  # Notarization requires the hardened runtime and a timestamp.
  codesign --force --options runtime --timestamp --sign "$SIGNING_IDENTITY" "$app"
else
  codesign --force --sign - "$app"
fi
echo "built $app"
