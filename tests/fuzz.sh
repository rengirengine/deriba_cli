#!/usr/bin/env bash
# This script runs each Go fuzz target for FUZZTIME (10s by default). It limits the minimization of a failing
# input to 10 seconds, so that failures are reported quickly.
set -euo pipefail
fuzztime="${FUZZTIME:-10s}"
cd "$(dirname "$0")/../go"
# The variables are necessary, because set -e ignores a failing command substitution in the list of a for
# loop. With them, a package that does not compile stops the script.
packages=$(go list ./...)
for package in $packages; do
  tests=$(go test -list '^Fuzz' "$package")
  for target in $(grep '^Fuzz' <<<"$tests" || true); do
    echo "== $package $target ($fuzztime)"
    go test -run '^$' -fuzz "^${target}\$" -fuzztime "$fuzztime" -fuzzminimizetime 10s "$package"
  done
done
