#!/usr/bin/env bash
# This script builds Deriba for all supported platforms and writes the binaries to the directory in the first
# argument (dist by default). It also runs go vet and compiles the tests of all packages for each platform,
# which includes platform-specific test code.
set -euo pipefail
platforms="darwin/arm64 darwin/amd64 linux/arm64 linux/amd64"
mkdir -p "${1:-dist}"
out="$(cd "${1:-dist}" && pwd)" # an absolute path, because the script changes directory below
cd "$(dirname "$0")/../../go"
for platform in $platforms; do
  os=${platform%/*} arch=${platform#*/}
  printf '%-15s' "$os/$arch"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -o "$out/deriba-$os-$arch" ./cmd/deriba
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go test -c -o /dev/null ./... >/dev/null
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go vet ./...
  echo "binary, test binaries and vet ok"
done
