#!/bin/sh
# This script builds the notifier app and prints its menu for the example cards in wiki/json.md. It checks the
# texts and the commands of the menu. It then writes a ping log and checks that the menu detects a lost
# connection.
set -eu
directory=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/menu-test.XXXXXX")
follower=
finish() {
  if [ -n "$follower" ]; then
    kill "$follower"
    wait "$follower" 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap finish EXIT
sh "$directory/build.sh" "$work" >/dev/null 2>&1
program="$work/DeribaNotifier.app/Contents/MacOS/deriba-notifier"

fail() {
  echo "$1" >&2
  exit 1
}

# example HEADING NUMBER prints the JSON example with this number below the heading.
example() {
  awk -v heading="## $1" -v wanted="$2" '
    /^## / { isHere = ($0 == heading) }
    isHere && /^```json/ { number++; isInside = 1; next }
    /^```/ { isInside = 0 }
    isHere && isInside && number == wanted' "$directory/../../../wiki/json.md"
}

# The menu runs this script instead of deriba.
cat >"$work/deriba" <<END
#!/bin/sh
case "\$*" in
--json) cat "$work/card" ;;
"connect --json") cat "$work/company" ;;
"fix turn_off_proxy --json")
  echo "deriba: note: this is no failure" >&2
  echo "deriba: Deriba did not change the setting, because a VPN or your company manages it" >&2
  exit 1
  ;;
"undo --json") exit 1 ;;
esac
END
chmod +x "$work/deriba"

# check NAME [COMMAND...] compares the menu with $work/expected, optionally after a click on the menu item
# with this command.
check() {
  name=$1
  shift
  "$program" --menu-lines "$work/deriba" "$@" >"$work/lines"
  diff "$work/expected" "$work/lines" || fail "the menu for $name is different"
}

example "The card" 1 >"$work/card"
example "\`deriba connect\`" 1 >"$work/company"
cat >"$work/expected" <<'END'
[Checking connection problem…]
[Connection problem]
Your Mac cannot reach websites because the DNS server is not responding.

Change the DNS server -> fix change_name_server --json
Until your DNS server responds again, Cloudflare or Quad9 receives the names of the websites that you open. Internal servers may be unreachable.

Example uses Deriba to measure and repair the internet connection of this Mac.
END
check "a problem"

example "The card" 2 >"$work/card"
echo '{"company": ""}' >"$work/company"
cat >"$work/expected" <<'END'
[]
The DNS server was not responding.
Your Mac can reach websites again. Deriba will restore your previous DNS server as soon as it responds.

Repair Internet Connection -> fix --json
Undo -> undo 20261227T080000-change_name_server --json
END
check "a repair, without a company"
check "a click that needs no reason" undo --json

{
  sed 1q "$work/expected"
  echo "Deriba did not change the setting, because a VPN or your company manages it."
  echo
  sed 1d "$work/expected"
} >"$work/failed"
mv "$work/failed" "$work/expected"
check "a click that failed" fix turn_off_proxy --json

# pings FILE SECOND RESULT adds the pings of one second to the log: to the router, to three servers with this
# result, and to a router that never responds. A negative result is a lost ping.
pings() {
  echo "{\"from\":$((1798361700000 + $2 * 1000)),\"until\":$((1798361700500 + $2 * 1000)),\"pings\":[[1,0,2900],[2,1,$3],[3,1,$3],[4,2,$3],[5,3,-1]]}" >>"$work/pings/$1"
}

# expect CHANGES waits until the menu has reported exactly these changes.
expect() {
  attempts=0
  until [ "$(paste -sd ' ' "$work/changes")" = "$1" ]; do
    attempts=$((attempts + 1))
    [ "$attempts" -lt 100 ] || fail "the menu noticed \"$(paste -sd ' ' "$work/changes")\" and not \"$1\" $2"
    sleep 0.1
  done
}

mkdir "$work/pings"
for second in 1 2 3 4 5; do pings 000001_a.jsonl "$second" 12000; done
"$program" --menu-log "$work/pings" >"$work/changes" &
follower=$!
sleep 1
pings 000001_a.jsonl 6 -1
expect "doubtful" "after the first lost pings"
pings 000001_a.jsonl 7 -1
expect "doubtful lost" "after the second ones"
pings 000001_a.jsonl 8 12000
expect "doubtful lost works" "after the answers"
pings 000001_a.jsonl 9 -1
expect "doubtful lost works doubtful" "after another lost ping"
# The recorder starts another file and assigns the server numbers again.
pings 000002_b.jsonl 10 12000
expect "doubtful lost works doubtful works" "in the next file"
# The Mac needs a few seconds to reconnect after sleep. Lost pings in this time must not count.
echo '{"pause":{"started_unix_milliseconds":1,"ended_unix_milliseconds":2,"cause":"sleep"}}' >>"$work/pings/000002_b.jsonl"
pings 000002_b.jsonl 4000 -1
pings 000002_b.jsonl 4001 -1
sleep 0.5
expect "doubtful lost works doubtful works" "after sleep"
echo "the test of the menu passed"
