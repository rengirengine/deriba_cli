#!/bin/sh
# This script signs all programs in the directory of the first argument, the staging directory of package.sh.
# Notarization requires that each Mach-O file is signed with a Developer ID, the hardened runtime and a secure
# timestamp. Otherwise, Gatekeeper blocks the programs after a download with a browser.
#
# SIGNING_IDENTITY contains the signing identity, for example "Developer ID Application: Name (TEAMID)". If it
# is not set, the programs are signed ad hoc. This signature also uses the hardened runtime, so that a local
# `make release` tests the programs with it.
set -eu
staging=$1
identity=${SIGNING_IDENTITY:--}

# A secure timestamp requires a certificate from Apple and access to Apple's timestamp server.
timestamp=--timestamp
if [ "$identity" = - ]; then
  timestamp=--timestamp=none
fi

sign() {
  codesign --force --options runtime "$timestamp" --sign "$identity" "$@"
}

# This loop skips the programs inside the notifier app, which is signed as a bundle below.
find "$staging" -type f ! -path '*.app/*' | while read -r file; do
  if file -b "$file" | grep -q '^Mach-O'; then
    sign "$file"
  fi
done

for app in "$staging"/lib/deriba/*.app; do
  if [ -d "$app" ]; then
    sign "$app"
  fi
done

find "$staging" -type f ! -path '*.app/*' | while read -r file; do
  if file -b "$file" | grep -q '^Mach-O'; then
    codesign --verify --strict "$file"
  fi
done
echo "signed all programs in $staging as $identity"
