#!/usr/bin/env bash
#
# This script checks the Go, C# and Swift code without running it. It stops at the first check that fails.
#
# Usage: tests/lint.sh (make lint)

set -eu
cd "$(dirname "$0")/../go"

unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
  printf 'Run gofmt -w on these files:\n%s\n' "$unformatted"
  exit 1
fi

# This check is optional here, because make quick also runs without golangci-lint. make lint requires it.
if command -v golangci-lint >/dev/null; then
  # Each run reads only the files for one operating system.
  for operating_system in darwin linux; do
    GOOS=$operating_system golangci-lint run ./...
  done
fi

# The build scripts do not treat warnings as errors, because a newer compiler can report warnings for
# unchanged code. This check does.
if command -v xcrun >/dev/null; then
  for program in notifier wifi model; do
    xcrun swiftc -typecheck -warnings-as-errors -target "$(uname -m)-apple-macos13.0" "../contrib/macos/$program/"*.swift
  done
fi

# The build treats warnings as errors (csharp/Directory.Build.props).
cd ../csharp
dotnet=${DOTNET:-dotnet}
"$dotnet" build Deribad.slnx --verbosity quiet
"$dotnet" format Deribad.slnx --no-restore --verify-no-changes
