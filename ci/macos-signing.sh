#!/bin/sh
# This script prepares the signing and notarization of a macOS release on a GitHub runner with the secrets of
# the repository (see wiki/developers/release.md). It imports the two Developer ID certificates into a new
# keychain and writes the notary key to a file. It then sets SIGNING_IDENTITY, INSTALLER_IDENTITY and the
# NOTARY_ variables for the later steps of the job. make release signs and notarizes the programs.
# contrib/macos/package/build.sh signs and notarizes the package.
#
# Without the certificates, the programs are signed ad hoc and are not notarized. Without the notary key, they
# are signed with the certificate but are not notarized. The script prints a warning in both cases.
set -eu

if [ -z "${CERTIFICATE_P12_BASE64:-}" ]; then
  echo "::warning::The secrets for signing are not set. Therefore, the macOS archive and the package are not signed. Gatekeeper blocks them after a download with a browser (see wiki/developers/release.md)."
  exit 0
fi

keychain=$RUNNER_TEMP/signing.keychain-db
keychain_password=$(openssl rand -hex 24)
security create-keychain -p "$keychain_password" "$keychain"
security set-keychain-settings -lut 21600 "$keychain"
security unlock-keychain -p "$keychain_password" "$keychain"
printf '%s' "$CERTIFICATE_P12_BASE64" | base64 --decode > "$RUNNER_TEMP/certificate.p12"
security import "$RUNNER_TEMP/certificate.p12" -k "$keychain" -P "$CERTIFICATE_PASSWORD" -T /usr/bin/codesign -T /usr/bin/productbuild
rm -f "$RUNNER_TEMP/certificate.p12"
# This partition list allows codesign and productbuild to use the keys without a confirmation dialog.
security set-key-partition-list -S apple-tool:,apple: -s -k "$keychain_password" "$keychain" >/dev/null
# shellcheck disable=SC2046 # the list of keychains is split into its paths
security list-keychains -d user -s "$keychain" $(security list-keychains -d user | tr -d '"')
{
  echo "SIGNING_IDENTITY=$SIGNING_IDENTITY"
  echo "INSTALLER_IDENTITY=$INSTALLER_IDENTITY"
} >> "$GITHUB_ENV"

if [ -z "${NOTARY_KEY_P8_BASE64:-}" ]; then
  echo "::warning::The notary key is not set. Therefore, the macOS archive and the package are signed but are not notarized (see wiki/developers/release.md)."
  exit 0
fi
printf '%s' "$NOTARY_KEY_P8_BASE64" | base64 --decode > "$RUNNER_TEMP/notary.p8"
{
  echo "NOTARY_KEY_PATH=$RUNNER_TEMP/notary.p8"
  echo "NOTARY_KEY_ID=$NOTARY_KEY_ID"
  echo "NOTARY_ISSUER_ID=$NOTARY_ISSUER_ID"
} >> "$GITHUB_ENV"
