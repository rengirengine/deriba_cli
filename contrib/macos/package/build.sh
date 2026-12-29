#!/bin/sh
# Builds the package that companies install on their Macs with their management tool. The first argument is
# the directory of an extracted release archive (contrib/release/package.sh). The second argument is the
# output file.
#
# The package copies the programs to /opt/deriba and runs `deriba service install --system`. All companies
# receive the same package. Their settings are in a configuration profile.
#
# INSTALLER_IDENTITY selects the certificate for the signature, such as "Developer ID Installer: Name
# (TEAMID)". The package is notarized if NOTARY_KEY_PATH, NOTARY_KEY_ID and NOTARY_ISSUER_ID are set. macOS
# installs unsigned packages only with `sudo installer`.
set -eu
if [ $# -ne 2 ]; then
  echo "usage: build.sh ARCHIVE_DIRECTORY PACKAGE" >&2
  exit 2
fi
archive=$1
package=$2
directory=$(cd "$(dirname "$0")" && pwd)
version=$("$archive/bin/deriba" version | sed -n 's/^deriba \([^ ]*\) .*/\1/p')
work=$(mktemp -d "${TMPDIR:-/tmp}/deriba-package.XXXXXX")
trap 'rm -rf "$work"' EXIT

mkdir -p "$work/root/opt/deriba" "$work/scripts"
cp -R "$archive/bin" "$archive/lib" "$archive/share" "$work/root/opt/deriba/"
cp "$directory/uninstall.sh" "$work/root/opt/deriba/"
cp "$directory/preinstall" "$directory/postinstall" "$work/scripts/"
# The recorder runs under a different account than the owner of the files, so all users need read access. The
# extended attributes can contain the quarantine flag of a download.
chmod -R go=rX,u+w "$work/root"
xattr -cr "$work/root"

# By default, the Installer skips the notifier app if the Mac has a newer version, and replaces a copy in
# another folder instead of the one in /opt/deriba.
pkgbuild --quiet --analyze --root "$work/root" "$work/components.plist"
plutil -replace 0.BundleIsVersionChecked -bool NO "$work/components.plist"
plutil -replace 0.BundleIsRelocatable -bool NO "$work/components.plist"

minimum=$(sh "$directory/../../release/macos-minimum.sh" "$work/root/opt/deriba" | sed -n 's/.* run on macOS \([0-9.]*\) or newer$/\1/p')
pkgbuild --quiet --root "$work/root" --component-plist "$work/components.plist" --scripts "$work/scripts" --identifier org.deriba.package \
  --version "$version" --ownership recommended --install-location / --min-os-version "$minimum" "$work/deriba.pkg"
set -- --package "$work/deriba.pkg"
if [ -n "${INSTALLER_IDENTITY:-}" ]; then
  set -- "$@" --sign "$INSTALLER_IDENTITY" --timestamp
fi
productbuild --quiet "$@" "$package"
if [ -n "${NOTARY_KEY_PATH:-}" ]; then
  xcrun notarytool submit "$package" --key "$NOTARY_KEY_PATH" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID" --wait
  xcrun stapler staple "$package"
fi
echo "created the package $package for macOS $minimum or later"
