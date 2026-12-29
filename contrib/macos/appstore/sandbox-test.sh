#!/bin/sh
# This script tests the layout of the App Store app inside the App Sandbox of this Mac. It builds a test app
# with embed.sh, signs it ad hoc and runs the login agent of the test app with these commands:
#
#   deriba-agent config check      the configuration inside the agent bundle
#   deriba-agent ping              some pings of each ICMP probe type
#   deriba-agent start             the daemon, which starts the worker
#   deriba-agent status            until each target has been measured
#   deriba-agent hops              the route of the Traceroute target
#   deriba-agent stop
#
# The targets are 127.0.0.1 and ::1, so the test does not send packets to other computers. The agent stores
# its files in its container, ~/Library/Containers/org.rs.test.agent, which remains after the test. The script
# does not read the container, because macOS asks for permission when another program accesses it.
#
# Run make build before this script.
set -eu
script_directory=$(cd "$(dirname "$0")" && pwd)
root=${DERIBA_ROOT:-$(cd "$script_directory/../../.." && pwd)}
work=$(mktemp -d "${TMPDIR:-/tmp}/sandbox-test.XXXXXX")
# The test does not use an app group, because macOS asks for permission when an app without a provisioning
# profile uses one. The socket of the daemon is therefore in the container of the agent. The path of a socket
# must not exceed 103 bytes, so the identifier is short.
identifier=org.rs.test
app="$work/DeribaSandboxTest.app"
agent_bundle="$app/Contents/Helpers/DeribaAgent.app"
agent="$agent_bundle/Contents/MacOS/deriba-agent"
container="$HOME/Library/Containers/$identifier.agent/Data"

mkdir -p "$app/Contents/MacOS"
cat >"$app/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleIdentifier</key>
  <string>$identifier</string>
  <key>CFBundleName</key>
  <string>DeribaSandboxTest</string>
  <key>CFBundleExecutable</key>
  <string>DeribaSandboxTest</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
</dict>
</plist>
EOF
# The bundle requires a main executable, which the test does not run.
cp "$root/bin/deriba" "$app/Contents/MacOS/DeribaSandboxTest"
# The test app runs only on this Mac. The test unsets ARCHS and MACOSX_DEPLOYMENT_TARGET, so that embed.sh
# skips the checks for an Xcode build.
env -u EXPANDED_CODE_SIGN_IDENTITY -u APP_GROUP -u AGENT_LABEL -u ARCHS -u EXCLUDED_ARCHS \
  -u MACOSX_DEPLOYMENT_TARGET SIGNING_IDENTITY=- DERIBA_ROOT="$root" \
  sh "$script_directory/embed.sh" "$app"

# The sandbox allows the agent to read files in its own bundle, so the test stores its configuration there.
# The bundle then needs a new signature with the same entitlements.
configuration="$agent_bundle/Contents/Resources/sandbox-test.conf"
# On battery power, a laptop pings its targets only every 5 seconds. The fixed pace prevents this.
cat >"$configuration" <<'EOF'
*** Probes ***
+ ICMP
pace = fixed
+ ICMPv6
pace = fixed
+ Traceroute
pace = fixed
*** Targets ***
probe = ICMP
+ Loopback
++ IPv4
host = 127.0.0.1
++ IPv6
probe = ICMPv6
host = ::1
++ Hops
probe = Traceroute
host = 127.0.0.1
EOF
codesign --display --entitlements - --xml "$agent_bundle" >"$work/agent.entitlements" 2>/dev/null
codesign --force --sign - --timestamp=none --entitlements "$work/agent.entitlements" "$agent_bundle"
sed -e '/<!--/,/-->/d' -e '/<key>com.apple.security.application-groups<\/key>/,/<\/array>/d' \
  "$script_directory/app.entitlements" >"$work/app.entitlements"
codesign --force --sign - --timestamp=none --entitlements "$work/app.entitlements" "$app"
codesign --verify --strict --deep "$app"

# These variables select other files or programs for Deriba. The sandbox denies access outside the container
# and the bundle.
unset XDG_CONFIG_HOME XDG_DATA_HOME DERIBA_APP_GROUP DERIBAD DERIBA_NOTIFIER
export DERIBA_CONFIG="$configuration"
export XDG_STATE_HOME="$container"
# This shortens a minute of the recorder to 2 seconds to reduce the duration of the test.
export DERIBA_TEST_MINUTE_SECONDS=2
run() {
  echo "\$ deriba-agent $*"
  "$agent" "$@"
}
run config check
# By default, deriba ping selects the IP version from the routes to the internet. ipversion = 4 makes the
# result independent of these routes.
run ping --count 3 --set ipversion=4 127.0.0.1
run ping --count 3 --probe ICMPv6 ::1
run ping --count 3 --probe Traceroute --set ipversion=4 127.0.0.1
"$agent" stop >/dev/null 2>&1 || true
run start
trap '"$agent" stop >/dev/null 2>&1 || true' EXIT

# has_measured_everything succeeds when the latest minute contains a round-trip time for all three targets and
# the route has been measured.
has_measured_everything() {
  answers=$("$agent" status --json | grep -c '"median_milliseconds": *[0-9]' || true)
  [ "$answers" -eq 3 ] && "$agent" hops Loopback.Hops >/dev/null 2>&1
}
attempt=0
until has_measured_everything; do
  attempt=$((attempt + 1))
  if [ "$attempt" -gt 60 ]; then
    run status || true
    echo "sandbox-test.sh: the recorder did not measure all targets within 30 seconds" >&2
    exit 1
  fi
  sleep 0.5
done
run status
run hops Loopback.Hops
run stop
trap - EXIT
echo "the App Sandbox test passed with $app"
