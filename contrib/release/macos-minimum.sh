#!/bin/sh
# This script prints the oldest macOS version on which all programs in a directory run. The first argument is
# the directory. Each Mach-O file records the minimum macOS version for which it was built (minos), universal
# programs separately for each architecture.
#
# The script fails if a program requires a newer macOS than the version in the second argument, such as 13.0.
# A new version of Go or .NET can raise this version. package.sh checks the release archives with this script, and embed.sh checks the programs of the
# App Store app.
set -eu
staging=$1
limit=${2:-}

# vtool prints one minimum version for each architecture of a universal program.
find "$staging" -type f -perm -u+x | while read -r file; do
  xcrun vtool -show-build "$file" 2>/dev/null | awk '$1 == "minos" { print $2 }' | while read -r minimum; do
    echo "$minimum $file"
  done
done | awk -v limit="$limit" -v staging="$staging" '
  function number(version, parts) {
    split(version, parts, ".")
    return parts[1] * 10000 + parts[2] * 100 + parts[3]
  }
  {
    if (number($1) > number(newest)) newest = $1
    if (limit != "" && number($1) > number(limit)) {
      print substr($0, length($1) + 2) " requires macOS " $1 ", which is newer than the limit " limit
      too_new = 1
    }
  }
  END {
    if (newest == "") { print staging " does not contain programs"; exit 1 }
    if (too_new) exit 1
    print "the programs in " staging " run on macOS " newest " or newer"
  }'
