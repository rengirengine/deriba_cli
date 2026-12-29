#!/bin/sh
# This script packs the output of `make` into dist/deriba-VERSION-OS-ARCH.tar.gz. `make release` runs it and
# sets VERSION. The archive contains a directory of the same name with the following layout. Users extract it
# with --strip-components 1 into a prefix such as ~/.local or /usr/local.
#
#   bin/deriba
#   lib/deriba/deribad              the daemon and the licenses of .NET
#   lib/deriba/DeribaNotifier.app   macOS only
#   lib/deriba/deriba-wifi          macOS only
#   lib/deriba/deriba-model         macOS only
#   share/deriba/wiki/              the pages of the wiki for users
#
# The daemon is a native executable, so users do not need to install .NET. On Linux, it requires the C library
# of the build machine or a newer one. For this reason, the CI builds the Linux archives on Debian 11.
#
# On macOS, the programs are signed with the hardened runtime (see sign-macos.sh). They are also notarized if
# NOTARY_KEY_PATH is set (see notarize-macos.sh). The script starts the programs after signing, because an
# incorrect signature or entitlement causes an error only at runtime. If MACOS_MINIMUM is set, for example to
# 13.0, all programs must run on that macOS version (see macos-minimum.sh).
set -eu
dist=${1:-dist}
version=${VERSION:?VERSION is not set}
script_directory=$(cd "$(dirname "$0")" && pwd)
# deriba version prints the platform in the notation of Go, for example (darwin/arm64, go1.25.0). uname -m
# uses different names, such as aarch64 for arm64 on Linux.
platform=$(bin/deriba version | sed -n 's|.*(\([a-z0-9]*\)/\([a-z0-9]*\), .*|\1 \2|p')
os=${platform% *}
arch=${platform#* }
if [ -z "$platform" ]; then
  echo "the output of bin/deriba version does not contain a platform: $(bin/deriba version)"
  exit 1
fi

name="deriba-$version-$os-$arch"
staging="$dist/$name"
mkdir -p "$dist"
rm -rf "$staging" "$staging.tar.gz"
mkdir -p "$staging/bin" "$staging/lib/deriba" "$staging/share/deriba"
cp bin/deriba "$staging/bin/deriba"
# cp -L copies the release itself, because lib/deriba/deribad is a symbolic link to csharp/build.
cp -RL lib/deriba/deribad "$staging/lib/deriba/deribad"
if [ -d lib/deriba/DeribaNotifier.app ]; then
  cp -R lib/deriba/DeribaNotifier.app "$staging/lib/deriba/"
fi
if [ -f lib/deriba/deriba-model ]; then
  cp lib/deriba/deriba-model "$staging/lib/deriba/"
fi
if [ -f lib/deriba/deriba-wifi ]; then
  cp lib/deriba/deriba-wifi "$staging/lib/deriba/"
fi
# The pages in wiki/developers are not published, and wiki/README.md describes how to edit the wiki.
mkdir "$staging/share/deriba/wiki"
cp wiki/*.md "$staging/share/deriba/wiki/"
rm "$staging/share/deriba/wiki/README.md"

if [ "$os" = darwin ]; then
  # Xcode versions before 26 build this program without support for the language model.
  if ! otool -L "$staging/lib/deriba/deriba-model" | grep -q /FoundationModels; then
    echo "deriba-model was built without support for Apple Intelligence. Build it with Xcode 26 or later." >&2
    exit 1
  fi
  sh "$script_directory/sign-macos.sh" "$staging"
  sh "$script_directory/macos-minimum.sh" "$staging" "${MACOS_MINIMUM:-}"
fi

# The programs must run from the layout of the archive, without an installed .NET or Go.
"$staging/bin/deriba" version
# This command starts the trial period in the home directory, so it runs with an empty one.
if [ -n "${DERIBA_LICENSE_PUBLIC_KEY:-}" ] &&
  env -i HOME="$(mktemp -d)" "$staging/bin/deriba" license --json | grep -q '"unlimited"'; then
  echo "bin/deriba does not check licenses, because DERIBA_LICENSE_PUBLIC_KEY or DERIBA_WEBSITE was wrong or missing during the build." >&2
  exit 1
fi
"$staging/lib/deriba/deribad/bin/deribad" version

if [ "$os" = darwin ] && [ -n "${NOTARY_KEY_PATH:-}" ]; then
  sh "$script_directory/notarize-macos.sh" "$staging"
fi

tar -C "$dist" -czf "$staging.tar.gz" "$name"
echo "Created the release archive $staging.tar.gz."
