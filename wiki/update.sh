#!/bin/sh
# Checks the Markdown files of the wiki and updates the generated files:
#   the command line   go/internal/wiki/pages.json
#   the website and the dashboard   ../deriba_cloud/web/src/wiki/pages.json
#   the Mac app   ../deriba_macos/Sources/Deriba/Help/HelpPages.json, and HelpPagesOfAppStore.json
#
# Usage: wiki/update.sh (make wiki)
#        wiki/update.sh --check   reports outdated files without changing them
set -eu
cd "$(dirname "$0")/../go"
check=${1:-}

write() {
  go run ./cmd/wiki $check "$@"
}

write internal/wiki/pages.json

cloud=../../deriba_cloud/web
if [ -d "$cloud" ]; then
  write "$cloud/src/wiki/pages.json"
else
  echo "Skipped the website: there is no deriba_cloud beside deriba_cli."
fi

app=../../deriba_macos/Sources/Deriba/Help
if [ -d "$app" ]; then
  write -app "$app/HelpPages.json"
  write -app-store "$app/HelpPagesOfAppStore.json"
else
  echo "Skipped the Mac app: there is no deriba_macos beside deriba_cli."
fi

if [ -n "$check" ]; then
  echo "The wiki is up to date everywhere."
  exit
fi
make -C .. --no-print-directory build-go
if [ -d "$cloud/node_modules" ]; then
  (cd "$cloud" && npm run --silent build > /dev/null)
fi
echo "The wiki is updated. Build the Mac app again to include the changes there."
