#!/bin/sh
# This script tests embed.sh with a test app. It embeds the output of `make build` into the test app and
# checks the bundle of the agent. It does not start the embedded programs. Run make build before this script.
#
# The agent and the notifier must have the versions and the minimum macOS version of the app, and the Wi-Fi
# program must inherit the sandbox. embed.sh must fail if a program lacks an architecture of the app or
# requires a newer macOS than the deployment target. In a Debug build, it must print warnings instead. An
# arm64 slice must satisfy arm64e.
set -eu
script_directory=$(cd "$(dirname "$0")" && pwd)
root=${DERIBA_ROOT:-$(cd "$script_directory/../../.." && pwd)}
work=$(mktemp -d "${TMPDIR:-/tmp}/embed-test.XXXXXX")
trap 'rm -rf "$work"' EXIT
identifier=org.rs.embed-test
app="$work/DeribaEmbedTest.app"
agent_bundle="$app/Contents/Helpers/DeribaAgent.app"
notifier="$agent_bundle/Contents/Helpers/DeribaNotifier.app"

fail() {
  echo "embed-test.sh: $1" >&2
  exit 1
}

# make_app creates the test app. The first argument is the minimum macOS version for its Info.plist. If the
# argument is empty, the Info.plist does not contain this key.
make_app() {
  rm -rf "$app"
  mkdir -p "$app/Contents/MacOS"
  cat >"$app/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key>
  <string>$identifier</string>
  <key>CFBundleName</key>
  <string>DeribaEmbedTest</string>
  <key>CFBundleExecutable</key>
  <string>DeribaEmbedTest</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>1.2.3</string>
  <key>CFBundleVersion</key>
  <string>42</string>
</dict>
</plist>
EOF
  if [ -n "$1" ]; then
    plutil -insert LSMinimumSystemVersion -string "$1" "$app/Contents/Info.plist"
  fi
}

# embed runs embed.sh on the test app with the variables in the arguments, such as ARCHS=arm64. It unsets all
# other Xcode variables and writes the output to $work/output.
embed() {
  env -u EXPANDED_CODE_SIGN_IDENTITY -u APP_GROUP -u AGENT_LABEL -u ARCHS -u EXCLUDED_ARCHS \
    -u MACOSX_DEPLOYMENT_TARGET -u ACTION SIGNING_IDENTITY=- DERIBA_ROOT="$root" "$@" \
    sh "$script_directory/embed.sh" "$app" >"$work/output" 2>&1
}

embed_succeeds() {
  if ! embed "$@"; then
    cat "$work/output" >&2
    fail "embed.sh failed with $*"
  fi
}

# embed_fails stops the test unless embed.sh fails and its output contains the first argument. The remaining
# arguments are passed to embed.
embed_fails() {
  expected=$1
  shift
  if embed "$@"; then
    fail "embed.sh succeeded with $*"
  fi
  if ! grep -F -q "$expected" "$work/output"; then
    cat "$work/output" >&2
    fail "the output of embed.sh with $* lacks \"$expected\""
  fi
}

# check_bundles compares the versions of the agent and the notifier with those of the test app, and their
# minimum macOS version with the first argument.
check_bundles() {
  for info in "$agent_bundle/Contents/Info.plist" "$notifier/Contents/Info.plist"; do
    if [ ! -f "$info" ]; then
      continue
    fi
    for setting in CFBundleShortVersionString=1.2.3 CFBundleVersion=42 LSMinimumSystemVersion="$1"; do
      key=${setting%%=*}
      value=$(/usr/libexec/PlistBuddy -c "Print :$key" "$info" 2>/dev/null || true)
      if [ "$value" != "${setting#*=}" ]; then
        fail "${info#"$app"/} contains \"$value\" at $key instead of \"${setting#*=}\""
      fi
    done
  done
}

make_app 14.2
embed_succeeds APP_GROUP=ABCDE12345.deriba
check_bundles 14.2
if [ -d "$root/lib/deriba/DeribaNotifier.app" ]; then
  if [ ! -d "$notifier" ]; then
    fail "the agent bundle lacks the notifier"
  fi
  value=$(/usr/libexec/PlistBuddy -c "Print :CFBundleIdentifier" "$notifier/Contents/Info.plist")
  if [ "$value" != "$identifier.notifier" ]; then
    fail "the identifier of the notifier is $value instead of $identifier.notifier"
  fi
fi
# These programs run inside the sandbox of the daemon or of the app and need the entitlement that inherits it.
for program in deriba-wifi deriba-model; do
  if [ ! -f "$root/lib/deriba/$program" ]; then
    continue
  fi
  if [ ! -x "$agent_bundle/Contents/Helpers/$program" ]; then
    fail "the agent bundle lacks $program"
  fi
  if ! codesign -d --entitlements - --xml "$agent_bundle/Contents/Helpers/$program" 2>/dev/null | grep -q "com.apple.security.inherit"; then
    fail "$program lacks the entitlement com.apple.security.inherit"
  fi
done
codesign --verify --strict --deep "$agent_bundle"
echo "the agent and the notifier carry the versions and the minimum macOS version of the app"

# If neither the app nor Xcode declares a minimum macOS version, embed.sh uses the one of agent-Info.plist.
# Without the variables of Xcode, it does not check the architectures and versions of the programs.
make_app ""
embed_succeeds
check_bundles "$(/usr/libexec/PlistBuddy -c "Print :LSMinimumSystemVersion" "$script_directory/agent-Info.plist")"
echo "the agent and the notifier declare the minimum macOS version of the template for an app without one"

# The values for ARCHS and MACOSX_DEPLOYMENT_TARGET come from the architectures of deriba and the highest
# minimum macOS version of the programs.
present=$(lipo -archs "$root/bin/deriba")
missing=
for architecture in x86_64 arm64; do
  case " $present " in
  *" $architecture "*) ;;
  *) missing=$architecture ;;
  esac
done
newest=$(find "$agent_bundle" -type f -perm -u+x | while read -r file; do
  xcrun vtool -show-build "$file" 2>/dev/null | awk '$1 == "minos" { print $2 }'
done | sort -t . -k 1,1n -k 2,2n -k 3,3n | tail -n 1)
older="$((${newest%%.*} - 1)).0"

embed_succeeds ARCHS="$present $missing" EXCLUDED_ARCHS="$missing" MACOSX_DEPLOYMENT_TARGET="$newest"
check_bundles "$newest"
echo "embed.sh accepts the programs for the architectures $present and macOS $newest"

case " $present " in
*" arm64 "*)
  embed_succeeds ARCHS="arm64 arm64e" EXCLUDED_ARCHS="$missing"
  echo "embed.sh accepts the arm64 programs for ARCHS=arm64 arm64e"
  ;;
esac

embed_fails "require a newer macOS than MACOSX_DEPLOYMENT_TARGET" MACOSX_DEPLOYMENT_TARGET="$older"
echo "embed.sh rejects MACOSX_DEPLOYMENT_TARGET=$older, because a program requires macOS $newest"

# Xcode sets ACTION to build for an app that runs only on this Mac, for example in a Debug build. embed.sh
# then reports the problems as warnings.
embed_succeeds ACTION=build MACOSX_DEPLOYMENT_TARGET="$older"
if ! grep -F -q "warning: embed.sh: the programs require a newer macOS than MACOSX_DEPLOYMENT_TARGET" "$work/output"; then
  cat "$work/output" >&2
  fail "embed.sh did not warn about MACOSX_DEPLOYMENT_TARGET=$older with ACTION=build"
fi
echo "embed.sh warns about MACOSX_DEPLOYMENT_TARGET=$older in a build for this Mac (ACTION=build)"

if [ -n "$missing" ]; then
  embed_fails "lacks the architecture $missing" ARCHS="$present $missing"
  echo "embed.sh rejects ARCHS=$present $missing, because the programs lack $missing"
  embed_succeeds ACTION=build ARCHS="$present $missing"
  if ! grep -F -q "warning: embed.sh: the programs lack architectures in ARCHS" "$work/output"; then
    cat "$work/output" >&2
    fail "embed.sh did not warn about ARCHS=$present $missing with ACTION=build"
  fi
  echo "embed.sh warns about ARCHS=$present $missing in a build for this Mac (ACTION=build)"
else
  echo "Deriba is universal. Therefore, the test of a missing architecture does not run."
fi
echo "the test of embed.sh passed"
