#!/bin/sh
# This script notarizes the signed programs in the directory of the first argument. Apple then stores a ticket
# for the signature of each program, which Gatekeeper retrieves online after a download. The script also
# staples the ticket to the notifier app, so that Gatekeeper can verify the app offline.
#
# The following environment variables contain the App Store Connect API key.
#
#   NOTARY_KEY_PATH    the .p8 file of the API key
#   NOTARY_KEY_ID      its key ID
#   NOTARY_ISSUER_ID   the issuer ID of the team
set -eu
staging=$1
submission="$staging.notarize.zip"

ditto -c -k --keepParent "$staging" "$submission"
xcrun notarytool submit "$submission" \
  --key "$NOTARY_KEY_PATH" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID" --wait
rm -f "$submission"

for app in "$staging"/lib/deriba/*.app; do
  if [ -d "$app" ]; then
    xcrun stapler staple "$app"
  fi
done
echo "Apple notarized the programs in $staging"
