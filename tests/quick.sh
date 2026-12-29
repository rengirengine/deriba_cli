#!/usr/bin/env bash
#
# This script runs the checks that each commit must pass: tests/lint.sh, the quick Go tests, the test of the
# menu for employees, and the C# tests without the real worker. The checks run in parallel. The script prints
# the output of a check only if it fails.
#
# Usage: tests/quick.sh (make quick)

set -uo pipefail
cd "$(dirname "$0")/.."

logs=$(mktemp -d)
trap 'rm -rf "$logs"' EXIT

# The tests of the commands change environment variables of their process, so they cannot run in parallel
# within one process. They are distributed over several processes.
command_parts=4

check_lint() {
  bash tests/lint.sh
}

# -count=1 disables the test cache. The tests also read wiki/ and tests/fixtures, and Go does not detect
# changes to files outside go/.
check_go() {
  cd go && "${GO:-go}" list ./... | grep -v '/cmd/deriba$' | xargs "${GO:-go}" test -short -count=1
}

# check_commands PART runs one part of the tests of the commands. The test binary lists the tests, so new
# tests are assigned to a part automatically.
check_commands() {
  cd go/cmd/deriba || return 1
  local names
  names=$("$logs/commands.test" -test.list . | awk -v part="$1" -v parts="$command_parts" 'NR % parts == part' | paste -sd '|' -)
  [ -n "$names" ] && "$logs/commands.test" -test.short -test.run "^($names)\$" -test.timeout 5m
}

# The version of .NET is specified in csharp/global.json, which applies only in this directory.
check_csharp() {
  cd csharp && "${DOTNET:-dotnet}" test tests/Deribad.Tests.csproj --no-build
}

check_menu() {
  if command -v xcrun >/dev/null; then
    sh contrib/macos/notifier/menu-test.sh
  fi
}

run_check() {
  local name=$1
  shift
  ("$@") >"$logs/$name" 2>&1
  echo $? >"$logs/$name.status"
}

# tests/lint.sh builds the C# programs, and two builds in the same directory cannot run at the same time.
run_lint_and_csharp_tests() {
  run_check lint check_lint
  run_check csharp check_csharp
}

run_command_tests() {
  if ! (cd go && "${GO:-go}" test -c -o "$logs/commands.test" ./cmd/deriba) >"$logs/build" 2>&1; then
    for part in $(seq 0 $((command_parts - 1))); do
      cp "$logs/build" "$logs/commands-$part"
      echo 1 >"$logs/commands-$part.status"
    done
    return
  fi
  for part in $(seq 0 $((command_parts - 1))); do
    run_check "commands-$part" check_commands "$part" &
  done
  wait
}

run_lint_and_csharp_tests &
run_check go check_go &
run_check menu check_menu &
run_command_tests &
wait

failed=0
for check in lint menu go $(seq -f 'commands-%g' 0 $((command_parts - 1))) csharp; do
  if [ "$(cat "$logs/$check.status")" = 0 ]; then
    echo "ok: $check"
  else
    cat "$logs/$check"
    echo "failed: $check" >&2
    failed=1
  fi
done
exit "$failed"
