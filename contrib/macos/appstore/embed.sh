#!/bin/sh
# This script embeds Deriba and the daemon in the bundle of the App Store app and signs the embedded programs
# for the App Sandbox. The first argument is the app bundle. The script copies the output of `make build` in
# this repository into this layout:
#
#   Contents/Helpers/DeribaAgent.app        the bundle of the login agent
#     Contents/MacOS/deriba-agent             the login agent
#     Contents/Helpers/deriba                 the worker and the commands of the app
#     Contents/Helpers/DeribaNotifier.app     the desktop notifications, when make built them
#     Contents/Helpers/deriba-wifi            the reader of the Wi-Fi connection, when make built it
#     Contents/Helpers/deriba-model           the program that asks the model of Apple, when make built it
#     Contents/Resources/deribad              the daemon
#   Contents/Library/LaunchAgents/LABEL.plist  the definition of the login agent
#
# The agent bundle and the notifier app get the versions and the minimum macOS version of the app.
#
# The script can run in a Run Script phase of the app target in Xcode, which signs the app afterwards. Declare
# the Info.plist of the app as an input file of the phase, so that Xcode writes it first.
# wiki/developers/app-store.md describes the layout and the release steps.
#
# These variables change the defaults:
#
#   SIGNING_IDENTITY   the identity of the signatures, such as "Apple
#                      Distribution: Name (TEAMID)". The default is
#                      EXPANDED_CODE_SIGN_IDENTITY, which Xcode sets. The
#                      programs are signed ad hoc when neither variable is
#                      set.
#   APP_GROUP          the app group of the app and the agent, such as
#                      TEAMID.deriba. Without an app group, the agent keeps
#                      its files in its own container, which the app cannot
#                      access.
#   AGENT_LABEL        the label of the login agent. The default is the
#                      bundle identifier of the app followed by .agent.
#   DERIBA_ROOT        the repository with the output of make. The default
#                      is the repository of this script.
#
# Xcode also sets ARCHS to the architectures of the app and MACOSX_DEPLOYMENT_TARGET to its minimum macOS
# version. The script fails if an embedded program lacks an architecture in ARCHS that EXCLUDED_ARCHS does not
# list, or requires a newer macOS than MACOSX_DEPLOYMENT_TARGET. If a variable is not set, the script skips
# the check. If Xcode sets ACTION to build, as in a Debug build, the script prints warnings instead, because
# the app then runs only on this Mac. For an archive, Xcode sets ACTION to install.
#
# The Mac App Store requires neither the hardened runtime nor a secure timestamp, so the signatures omit both.
set -eu
if [ $# -ne 1 ]; then
  echo "usage: embed.sh APP_BUNDLE" >&2
  exit 2
fi
app=$1
script_directory=$(cd "$(dirname "$0")" && pwd)
root=${DERIBA_ROOT:-$(cd "$script_directory/../../.." && pwd)}
identity=${SIGNING_IDENTITY:-${EXPANDED_CODE_SIGN_IDENTITY:--}}
app_group=${APP_GROUP:-}
contents="$app/Contents"
agent_bundle="$contents/Helpers/DeribaAgent.app"
agent_contents="$agent_bundle/Contents"
daemon="$agent_contents/Resources/deribad"

if [ ! -f "$contents/Info.plist" ]; then
  echo "embed.sh: $app is not an app bundle, because Contents/Info.plist is missing" >&2
  exit 1
fi
if [ ! -x "$root/bin/deriba" ] || [ ! -x "$root/lib/deriba/deribad/bin/deribad" ]; then
  echo "embed.sh: bin/deriba or lib/deriba/deribad does not exist in $root. Run make build in this folder." >&2
  exit 1
fi
# sed inserts these values into plists, so other characters could change the generated XML.
app_identifier=$(/usr/libexec/PlistBuddy -c "Print :CFBundleIdentifier" "$contents/Info.plist")
agent_identifier="$app_identifier.agent"
agent_label=${AGENT_LABEL:-$agent_identifier}
for name in "$app_identifier" "$agent_label" "$app_group"; do
  case $name in
  *[!A-Za-z0-9.-]*)
    echo "embed.sh: $name contains characters other than letters, digits, dots and hyphens" >&2
    exit 1
    ;;
  esac
done
# The agent and the notifier get the versions and the minimum macOS version of the app. Xcode writes the
# latter into the Info.plist as LSMinimumSystemVersion. If the key is missing, the script uses
# MACOSX_DEPLOYMENT_TARGET.
app_version=$(/usr/libexec/PlistBuddy -c "Print :CFBundleShortVersionString" "$contents/Info.plist" 2>/dev/null || echo 1.0)
app_build=$(/usr/libexec/PlistBuddy -c "Print :CFBundleVersion" "$contents/Info.plist" 2>/dev/null || echo 1)
app_minimum=$(/usr/libexec/PlistBuddy -c "Print :LSMinimumSystemVersion" "$contents/Info.plist" 2>/dev/null || true)
app_minimum=${app_minimum:-${MACOSX_DEPLOYMENT_TARGET:-}}

sign() {
  codesign --force --sign "$identity" --timestamp=none "$@"
}
# sign_inheriting signs a program that a sandboxed process starts. The program inherits the sandbox of that
# process.
sign_inheriting() {
  sign --identifier "$app_identifier.$(basename "$1")" \
    --entitlements "$script_directory/inherit.entitlements" "$1"
}

work=$(mktemp -d "${TMPDIR:-/tmp}/embed.XXXXXX")
trap 'rm -rf "$work"' EXIT
# The first expression removes the comments of the templates. The placeholders are matched together with their
# <string> tags, because APP_GROUP also occurs in the key DERIBA_APP_GROUP.
if [ -n "$app_group" ]; then
  sed -e '/<!--/,/-->/d' -e "s|<string>APP_GROUP</string>|<string>$app_group</string>|" \
    "$script_directory/agent.entitlements" >"$work/agent.entitlements"
  sed -e '/<!--/,/-->/d' -e "s|<string>AGENT_LABEL</string>|<string>$agent_label</string>|" \
    -e "s|<string>APP_IDENTIFIER</string>|<string>$app_identifier</string>|" \
    -e "s|<string>APP_GROUP</string>|<string>$app_group</string>|" \
    "$script_directory/agent.plist" >"$work/agent.plist"
else
  sed -e '/<!--/,/-->/d' -e '/<key>com.apple.security.application-groups<\/key>/,/<\/array>/d' \
    "$script_directory/agent.entitlements" >"$work/agent.entitlements"
  sed -e '/<!--/,/-->/d' -e '/<key>EnvironmentVariables<\/key>/,/<\/dict>/d' \
    -e "s|<string>AGENT_LABEL</string>|<string>$agent_label</string>|" \
    -e "s|<string>APP_IDENTIFIER</string>|<string>$app_identifier</string>|" \
    "$script_directory/agent.plist" >"$work/agent.plist"
fi
sed -e '/<!--/,/-->/d' "$script_directory/agent-Info.plist" >"$work/agent-Info.plist"
plutil -replace CFBundleIdentifier -string "$agent_identifier" "$work/agent-Info.plist"
# The agent sends packets to the local network and needs the usage description of the app for the permission
# dialog.
local_network_reason=$(/usr/libexec/PlistBuddy -c "Print :NSLocalNetworkUsageDescription" "$contents/Info.plist" 2>/dev/null || true)
if [ -n "$local_network_reason" ]; then
  plutil -replace NSLocalNetworkUsageDescription -string "$local_network_reason" "$work/agent-Info.plist"
fi
notifier_source="$root/lib/deriba/DeribaNotifier.app"
if [ -d "$notifier_source" ]; then
  cp "$notifier_source/Contents/Info.plist" "$work/notifier-Info.plist"
  plutil -replace CFBundleIdentifier -string "$app_identifier.notifier" "$work/notifier-Info.plist"
fi
# If neither the app nor Xcode declares a minimum macOS version, the one of agent-Info.plist applies.
if [ -z "$app_minimum" ]; then
  app_minimum=$(/usr/libexec/PlistBuddy -c "Print :LSMinimumSystemVersion" "$work/agent-Info.plist")
fi
# App Store Connect also checks the versions of nested bundles and accepts only one to three integers
# separated by periods. The notifier from make has the output of git describe as its version, such as
# v1.2.0-3-gabc1234.
for info in "$work"/*-Info.plist; do
  plutil -replace CFBundleShortVersionString -string "$app_version" "$info"
  plutil -replace CFBundleVersion -string "$app_build" "$info"
  plutil -replace LSMinimumSystemVersion -string "$app_minimum" "$info"
done
plutil -lint "$work/agent.entitlements" "$work/agent.plist" "$work"/*-Info.plist >/dev/null
# check_value stops the script unless the plist $1 contains the value $3 at the key path $2.
check_value() {
  value=$(/usr/libexec/PlistBuddy -c "Print :$2" "$1" 2>/dev/null || true)
  if [ "$value" != "$3" ]; then
    echo "embed.sh: the generated $(basename "$1") contains \"$value\" at $2 instead of \"$3\"" >&2
    exit 1
  fi
}
check_value "$work/agent.plist" Label "$agent_label"
check_value "$work/agent.plist" AssociatedBundleIdentifiers:0 "$app_identifier"
if [ -n "$app_group" ]; then
  check_value "$work/agent.plist" EnvironmentVariables:DERIBA_APP_GROUP "$app_group"
  check_value "$work/agent.entitlements" com.apple.security.application-groups:0 "$app_group"
fi
for info in "$work"/*-Info.plist; do
  check_value "$info" CFBundleShortVersionString "$app_version"
  check_value "$info" CFBundleVersion "$app_build"
  check_value "$info" LSMinimumSystemVersion "$app_minimum"
done

# macOS terminates a program that has sandbox entitlements of its own if a sandboxed process starts it.
# launchd starts the agent, which has its own sandbox. The daemon starts the worker, which inherits the
# sandbox. The agent bundle therefore contains two copies of Deriba with different entitlements.
rm -rf "$agent_bundle"
mkdir -p "$agent_contents/MacOS" "$agent_contents/Helpers" "$agent_contents/Resources" "$contents/Library/LaunchAgents"
cp "$work/agent-Info.plist" "$agent_contents/Info.plist"
cp "$root/bin/deriba" "$agent_contents/MacOS/deriba-agent"
cp "$root/bin/deriba" "$agent_contents/Helpers/deriba"
notifier="$agent_contents/Helpers/DeribaNotifier.app"
if [ -d "$notifier_source" ]; then
  cp -R "$notifier_source" "$agent_contents/Helpers/"
  cp "$work/notifier-Info.plist" "$notifier/Contents/Info.plist"
fi
wifi_program="$agent_contents/Helpers/deriba-wifi"
if [ -f "$root/lib/deriba/deriba-wifi" ]; then
  cp "$root/lib/deriba/deriba-wifi" "$wifi_program"
fi
model_program="$agent_contents/Helpers/deriba-model"
if [ -f "$root/lib/deriba/deriba-model" ]; then
  cp "$root/lib/deriba/deriba-model" "$model_program"
fi
cp "$work/agent.plist" "$contents/Library/LaunchAgents/$agent_label.plist"

mkdir -p "$daemon/bin"
cp "$root/lib/deriba/deribad/bin/deribad" "$daemon/bin/deribad"
cp -R "$root/lib/deriba/deribad/licenses" "$daemon/licenses"
sign_inheriting "$daemon/bin/deribad"

if [ -d "$notifier" ]; then
  sign --entitlements "$script_directory/inherit.entitlements" "$notifier"
fi
# The worker starts deriba-wifi, and the commands start deriba-model. Both inherit the sandbox.
for program in "$wifi_program" "$model_program"; do
  if [ -f "$program" ]; then
    sign_inheriting "$program"
  fi
done
sign_inheriting "$agent_contents/Helpers/deriba"
sign --entitlements "$work/agent.entitlements" "$agent_bundle"

# The signature of the agent bundle covers the daemon only as resources, so the script verifies the signature
# of each program. It also lists the programs for the checks below.
find "$agent_contents" -type f | while read -r file; do
  if file -b "$file" | grep -q '^Mach-O'; then
    codesign --verify --strict "$file"
    echo "$file"
  fi
done >"$work/programs"
codesign --verify --strict --deep "$agent_bundle"

# The Mac App Store offers the app to all Macs with an architecture in ARCHS and at least
# MACOSX_DEPLOYMENT_TARGET. However, make builds the programs only for the architecture of this Mac. The
# script compares the programs with both variables.
#
# report_problem prints its arguments and records that a problem occurred. Xcode displays lines that begin
# with "warning:" as warnings.
problems=
report_problem() {
  if [ "${ACTION:-}" = build ]; then
    echo "warning: embed.sh: $*" >&2
  else
    echo "embed.sh: $*" >&2
  fi
  problems=1
}
# Macs that run arm64e programs also run arm64 programs, and the embedded programs run in separate processes.
# An arm64 slice therefore satisfies arm64e and its variants, such as arm64e.x1. Go cannot build arm64e
# programs.
lacks_architecture=
architectures=
for architecture in ${ARCHS:-}; do
  case " ${EXCLUDED_ARCHS:-} " in
  *" $architecture "*) continue ;;
  esac
  case $architecture in
  arm64e*) architecture=arm64 ;;
  esac
  case " $architectures " in
  *" $architecture "*) ;;
  *) architectures="$architectures $architecture" ;;
  esac
done
if [ -n "$architectures" ]; then
  while read -r file; do
    contained=" $(lipo -archs "$file" || true) "
    for architecture in $architectures; do
      case $contained in
      *" $architecture "*) ;;
      *)
        report_problem "${file#"$app"/} lacks the architecture $architecture"
        lacks_architecture=1
        ;;
      esac
    done
  done <"$work/programs"
  if [ -n "$lacks_architecture" ]; then
    report_problem "the programs lack architectures in ARCHS (limit ARCHS to the architectures of the programs, or embed universal programs as wiki/developers/app-store.md describes)"
  fi
fi
if [ -n "${MACOSX_DEPLOYMENT_TARGET:-}" ]; then
  if (cd "$app" && sh "$script_directory/../../release/macos-minimum.sh" \
    Contents/Helpers/DeribaAgent.app "$MACOSX_DEPLOYMENT_TARGET") >"$work/minimum"; then
    cat "$work/minimum"
  else
    while read -r line; do
      report_problem "$line"
    done <"$work/minimum"
    report_problem "the programs require a newer macOS than MACOSX_DEPLOYMENT_TARGET (see wiki/developers/app-store.md)"
  fi
fi
if [ -n "$problems" ] && [ "${ACTION:-}" != build ]; then
  exit 1
fi
echo "embedded Deriba and the recorder in $app, signed as $identity"
