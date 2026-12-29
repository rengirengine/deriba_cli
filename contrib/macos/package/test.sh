#!/bin/sh
# Builds the company package from a release archive and checks its contents without installing it. The first
# argument is the directory of the extracted archive.
set -eu
archive=$1
directory=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/package-test.XXXXXX")
trap 'rm -rf "$work"' EXIT

fail() {
  echo "$*" >&2
  exit 1
}

for script in preinstall postinstall uninstall.sh build.sh; do
  sh -n "$directory/$script"
done
# This substitute for xcrun records the commands instead of sending the package to Apple.
mkdir "$work/tools"
cat >"$work/tools/xcrun" <<'END'
#!/bin/sh
case $1 in
notarytool | stapler) echo "$1 $2 $3" >>"$APPLE" ;;
*) exec /usr/bin/xcrun "$@" ;;
esac
END
chmod +x "$work/tools/xcrun"
PATH="$work/tools:$PATH" APPLE="$work/apple" NOTARY_KEY_PATH=key.p8 NOTARY_KEY_ID=key NOTARY_ISSUER_ID=issuer \
  sh "$directory/build.sh" "$archive" "$work/Deriba.pkg"
printf 'notarytool submit %s\nstapler staple %s\n' "$work/Deriba.pkg" "$work/Deriba.pkg" | diff - "$work/apple" ||
  fail "build.sh did not send the package to Apple for notarization"
pkgutil --expand-full "$work/Deriba.pkg" "$work/expanded"
payload="$work/expanded/deriba.pkg/Payload/opt/deriba"
scripts="$work/expanded/deriba.pkg/Scripts"
for script in preinstall postinstall; do
  [ -x "$scripts/$script" ] || fail "the package does not contain the script $script"
done
[ -x "$payload/uninstall.sh" ] || fail "the package does not contain the script uninstall.sh"

# Companies must be able to install an older version over a newer one.
for element in bundle-version relocate; do
  xmllint --xpath "count(//$element/bundle)" "$work/expanded/deriba.pkg/PackageInfo" | grep -qx 0 ||
    fail "the Installer skips or moves the notifier app, because PackageInfo lists it under $element"
done

# All files must belong to root and be writable only for root. Files whose names begin with ._ contain
# extended attributes.
lsbom "$work/expanded/deriba.pkg/Bom" | grep -v '/\._' >"$work/files"
awk -F '\t' '$3 != "0/0" && $3 != "0/80" { print; found = 1 } END { exit found }' "$work/files" ||
  fail "the files listed above do not belong to root"
awk -F '\t' '$2 !~ /^12/ && $2 ~ /[2367].$|[2367]$/ { print; found = 1 } END { exit found }' "$work/files" ||
  fail "users without administrator rights can change the files listed above"
awk -F '\t' '$2 ~ /^100/ && $2 !~ /[4567]$/ { print; found = 1 } END { exit found }' "$work/files" ||
  fail "the account of the recorder cannot read the files listed above"

# The programs must start, and their signatures must be valid.
"$payload/bin/deriba" version
find "$payload" -type f -perm -u+x | while read -r file; do
  if file -b "$file" | grep -q '^Mach-O'; then
    codesign --verify --strict "$file"
  fi
done
"$payload/lib/deriba/deribad/bin/deribad" version
echo "the test of the package passed"
