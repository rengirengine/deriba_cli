#!/bin/sh
# This script undoes the active repairs and removes Deriba from a Mac without asking for confirmation. A
# management tool runs it as root:
#
#   sudo /opt/deriba/uninstall.sh
set -eu
if [ "$(id -u)" != 0 ]; then
  echo "Administrator rights are required to remove Deriba. Run sudo /opt/deriba/uninstall.sh in the terminal." >&2
  exit 1
fi
/opt/deriba/bin/deriba service uninstall --system
if [ "$(readlink /usr/local/bin/deriba 2>/dev/null)" = /opt/deriba/bin/deriba ]; then
  rm /usr/local/bin/deriba
fi
pkgutil --forget org.deriba.package >/dev/null 2>&1 || true
rm -rf /opt/deriba
echo "Deriba is no longer installed on this Mac."
