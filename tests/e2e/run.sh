#!/usr/bin/env bash
# This script tests bin/deriba end to end, together with the daemon that `make` links at
# lib/deriba/deribad. The first argument can be the path of another deriba binary, such as the one in an
# extracted release archive. The script runs the Deriba commands from config init to stop in a temporary home
# directory and checks their output. Meanwhile, the daemon pings 127.0.0.1, traces the route to 127.0.0.1 and
# pings a host that does not exist. A minute of the recorder is shortened to 2 seconds to reduce the duration
# of the test.
set -euo pipefail

deriba="$(cd "$(dirname "${1:-bin/deriba}")" && pwd)/$(basename "${1:-bin/deriba}")"
home="$(mktemp -d)"
state="$(mktemp -d /tmp/deriba-e2e.XXXXXX)" # the length of a Unix socket path is limited
export HOME="$home" XDG_STATE_HOME="$state" NO_COLOR=1 DERIBA_TEST_MINUTE_SECONDS=2
unset XDG_CONFIG_HOME XDG_DATA_HOME DERIBA_CONFIG DERIBAD DERIBA_NOTIFIER

pass=0
step() { printf '%-60s' "$1"; }
ok() { echo "ok"; pass=$((pass + 1)); }
fail() {
  echo "FAILED: $1"
  echo "--- daemon log:"; cat "$state/deriba/deribad.log" 2>/dev/null || true
  exit 1
}
# output_contains PATTERN COMMAND... succeeds if COMMAND succeeds and a line of its output matches PATTERN. It
# reads the entire output first. In a pipe, grep -q could exit early and COMMAND would be killed by SIGPIPE,
# which pipefail reports as a failure.
output_contains() {
  local pattern=$1
  shift
  local output
  output=$("$@") || return 1
  grep -q -- "$pattern" <<<"$output"
}
cleanup() {
  "$deriba" stop >/dev/null 2>&1 || true
  rm -rf "$home" "$state"
}
trap cleanup EXIT

# metrics_port is the first unused port from 19375 upward. The daemon serves GET /metrics on it after the
# restart with --metrics-address below. The test uses /dev/tcp of bash, because curl is not installed on all
# test systems. The connection fails if no program listens on the port.
metrics_port=19375
while (exec 3<>"/dev/tcp/127.0.0.1/$metrics_port") 2>/dev/null; do
  metrics_port=$((metrics_port + 1))
done
# metrics_request REQUEST_LINE sends a request without a body, such as "GET /metrics", to metrics_port and
# prints the response.
metrics_request() {
  exec 3<>"/dev/tcp/127.0.0.1/$metrics_port"
  printf '%s HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n' "$1" >&3
  cat <&3
  exec 3<&-
}

if ! ping_error=$("$deriba" ping --count 1 127.0.0.1 2>&1 >/dev/null); then
  # All CI systems allow ICMP, so an error there must not lead to a skipped test.
  if [[ -n ${CI:-} ]]; then fail "deriba ping: $ping_error"; fi
  echo "skipped: ICMP to 127.0.0.1 does not work for this user here (see: $deriba doctor)"
  exit 0
fi

hook="$home/alert-hook"
# The hook writes one line per alert, with a vertical bar after each argument. It writes the whole line with a
# single echo, because two alert programs can run at the same time.
printf '#!/bin/sh\nline=$(printf "%%s|" "$@")\necho "$line" >> "%s/alerts.txt"\n' "$home" > "$hook"
chmod +x "$hook"

step "config init writes a starter configuration"
"$deriba" config init >/dev/null || fail "config init"
ok

config="$home/.config/deriba/config"
# On battery power, a laptop pings only every five seconds. The fixed pace prevents this.
cat > "$config" <<CONFIG
*** Probes ***
+ ICMP
interval = 1
pace = fixed
timeout = 0.5
+ Traceroute
interval = 1
pace = fixed
routeinterval = 2
timeout = 0.5

*** Alerts ***
to = |$hook
+ unreachable
type = loss
pattern = >50%
+ down
type = loss
pattern = >50%
edgetrigger = yes

*** Targets ***
probe = ICMP
alerts = unreachable,down
+ Local
++ Loopback
host = 127.0.0.1
++ Route
host = 127.0.0.1
probe = Traceroute
++ Nowhere
host = no-such-host.invalid
CONFIG

step "config check accepts it"
output_contains "does not contain errors. With this file, the recorder would measure" "$deriba" config check || fail "config check"
ok

step "start launches deribad"
output_contains "^The recorder is now measuring" "$deriba" start || fail "start"
ok

step "start refuses a second daemon"
if "$deriba" start 2>/dev/null; then fail "second start succeeded"; fi
ok

step "minutes are measured and shown by status"
for _ in $(seq 1 40); do
  if output_contains '"measured_until_unix_seconds": [0-9]' "$deriba" status --json; then break; fi
  sleep 0.5
done
output_contains "Local.Loopback" "$deriba" status || fail "status"
output_contains '"measured_until_unix_seconds": [0-9]' "$deriba" status --json || fail "no minute in 20 s"
ok

step "the daemon reports the version of its worker"
status_json=$("$deriba" status --json)
daemon_version=$(sed -n 's/.*"daemon_version": "\([^"]*\)".*/\1/p' <<<"$status_json")
worker_version=$(sed -n 's/.*"worker_version": "\([^"]*\)".*/\1/p' <<<"$status_json")
[[ -n $daemon_version && $daemon_version == "$worker_version" ]] ||
  fail "the daemon is version '$daemon_version', but its worker is version '$worker_version'"
ok

if [[ $(uname) == Darwin ]]; then
  step "deriba tend starts, starts again, and ends with the daemon"
  daemon_process_id=$(sed -n 's/.*"daemon_process_id": \([0-9]*\).*/\1/p' <<<"$status_json")
  process_id_of_tend() {
    ps -axo pid=,ppid=,command= | awk -v daemon="$daemon_process_id" '$2 == daemon && / tend$/ { print $1 }'
  }
  first_tend=""
  for _ in $(seq 1 20); do
    first_tend=$(process_id_of_tend)
    [[ -n $first_tend ]] && break
    sleep 0.25
  done
  [[ $first_tend =~ ^[0-9]+$ ]] || fail "deriba tend does not run: '$first_tend'"
  kill -KILL "$first_tend"
  second_tend=""
  for _ in $(seq 1 20); do
    second_tend=$(process_id_of_tend)
    [[ -n $second_tend && $second_tend != "$first_tend" ]] && break
    sleep 0.25
  done
  [[ $second_tend =~ ^[0-9]+$ && $second_tend != "$first_tend" ]] || fail "deriba tend did not start again"
  ok
fi

step "status reports the connection of the computer"
output_contains '"network": {' "$deriba" status --json || fail "status --json: $("$deriba" status --json)"
output_contains "^Since .*, the computer has .*been connected to the internet" "$deriba" status || fail "status: $("$deriba" status)"
ok

step "the alert program runs for the host that does not exist"
unreachable='^unreachable|Local\.Nowhere|loss: 100%|'
for _ in $(seq 1 40); do grep -q "$unreachable" "$home/alerts.txt" 2>/dev/null && break; sleep 0.5; done
grep -q "$unreachable" "$home/alerts.txt" || fail "alert program: $(cat "$home/alerts.txt" 2>/dev/null)"
ok

step "the edge-triggered alert is raised once"
nowhere_raised='^down|Local\.Nowhere|.*|no-such-host\.invalid|1|$'
for _ in $(seq 1 40); do grep -q "$nowhere_raised" "$home/alerts.txt" && break; sleep 0.5; done
[[ $(grep -c "$nowhere_raised" "$home/alerts.txt") == 1 ]] ||
  fail "raised alerts: $(grep "^down|" "$home/alerts.txt")"
ok

step "the state directory is private and keeps the active alert"
[[ $(ls -ld "$state/deriba" | cut -c1-10) == drwx------ ]] || fail "$(ls -ld "$state/deriba")"
for _ in $(seq 1 20); do
  grep -Eq '"alert_name": ?"down"' "$state/deriba/alerts.json" 2>/dev/null && break
  sleep 0.5
done
grep -Eq '"alert_name": ?"down"' "$state/deriba/alerts.json" || fail "alerts.json: $(cat "$state/deriba/alerts.json")"
ok

step "events lists the start and the alert"
output_contains "daemon_started" "$deriba" events || fail "events: daemon_started"
output_contains "alert_matched" "$deriba" events || fail "events: alert_matched"
ok

step "show draws the measured target"
# The chart consists of sections of several seconds and appears after the first section is complete.
for _ in $(seq 1 40); do
  if output_contains "The line represents the median" "$deriba" show Loopback --last 2m --width 40; then break; fi
  sleep 0.5
done
chart=$("$deriba" show Loopback --last 2m --width 40) || fail "show"
grep -q "^Local\.Loopback" <<<"$chart" || fail "show: $chart"
grep -q "The line represents the median" <<<"$chart" || fail "show: $chart"
ok

step "report and hops have answers from the loopback"
output_contains '"median_milliseconds": [0-9]' "$deriba" report --last 10m --json || fail "report"
output_contains "127.0.0.1 (target)" "$deriba" hops Route --last 10m || fail "hops: $("$deriba" hops Route --last 10m)"
ok

step "diagnose and outages explain the host that does not exist"
output_contains '"location": "name_resolution"' "$deriba" diagnose --last 1m --json || fail "diagnose: $("$deriba" diagnose --last 1m)"
output_contains '"kind": "outage"' "$deriba" outages --last 10m --json || fail "outages: $("$deriba" outages --last 10m)"
ok

# require_growing_numbers FIELD COMMAND... fails unless the values of FIELD increase from line to line in the
# output of COMMAND.
require_growing_numbers() {
  local field=$1
  shift
  local numbers
  numbers=$("$@" | sed -n "s/.*\"$field\": *\([0-9][0-9]*\).*/\1/p") || fail "$*"
  [[ $(wc -l <<<"$numbers") -gt 1 ]] || fail "$*: $numbers"
  [[ $numbers == "$(sort -n -u <<<"$numbers")" ]] || fail "$*: $numbers"
}

step "the numbers of the records and of the events grow"
require_growing_numbers record_number "$deriba" records
require_growing_numbers event_number "$deriba" events --json
ok

step "reload takes a changed configuration"
printf '++ Again\nhost = 127.0.0.1\n' >> "$config"
output_contains "4 targets" "$deriba" reload || fail "reload"
ok

step "reload --json prints the answer of the daemon"
output_contains '"measured_target_count": 4' "$deriba" reload --json || fail "reload --json: $("$deriba" reload --json)"
ok

step "alerts send-test --json prints each delivery"
output_contains '"succeeded": true' "$deriba" alerts send-test --json unreachable ||
  fail "alerts send-test --json: $("$deriba" alerts send-test --json unreachable)"
ok

step "the active alert is not raised again after a restart"
"$deriba" stop >/dev/null || fail "stop before the restart"
"$deriba" start --metrics-address "127.0.0.1:$metrics_port" >"$home/start.out" || fail "start after the stop"
started=$(date +%s)
for _ in $(seq 1 40); do
  measured_until=$("$deriba" status --json | sed -n 's/.*"measured_until_unix_seconds": \([0-9]*\).*/\1/p' | sort -n | tail -1)
  [[ -n "$measured_until" && "$measured_until" -gt $((started + 4)) ]] && break
  sleep 0.5
done
[[ -n "$measured_until" && "$measured_until" -gt $((started + 4)) ]] || fail "no minutes after the restart"
[[ $(grep -c "$nowhere_raised" "$home/alerts.txt") == 1 ]] || fail "raised again: $(grep "^down|" "$home/alerts.txt")"
if output_contains "alert_state_not_restored" "$deriba" events; then fail "the alert state was not restored"; fi
ok

step "the metrics address serves GET /metrics and nothing else"
grep -q "The recorder serves GET /metrics for Prometheus on 127.0.0.1:$metrics_port\." "$home/start.out" || fail "start: $(cat "$home/start.out")"
output_contains "The recorder serves GET /metrics for Prometheus on 127.0.0.1:$metrics_port\." "$deriba" status || fail "status"
metrics=$(metrics_request "GET /metrics") || fail "GET /metrics on port $metrics_port"
grep -q '^deriba_packet_loss_ratio{target="Local.Nowhere"} 1.0' <<<"$metrics" || fail "metrics: $metrics"
refusal=$(metrics_request "POST /v1/stop") || fail "POST /v1/stop on port $metrics_port"
grep -q "^HTTP/1.1 404 Not Found" <<<"$refusal" || fail "POST /v1/stop: $refusal"
"$deriba" status >/dev/null || fail "the daemon stopped after a POST /v1/stop on the metrics address"
ok

step "stop stops it and removes the socket"
last_tend=""
if [[ $(uname) == Darwin ]]; then
  daemon_process_id=$("$deriba" status --json | sed -n 's/.*"daemon_process_id": \([0-9]*\).*/\1/p')
  last_tend=$(process_id_of_tend)
fi
output_contains "^Deriba stopped the recorder" "$deriba" stop || fail "stop"
if [[ -n $last_tend ]]; then
  for _ in $(seq 1 20); do
    kill -0 "$last_tend" 2>/dev/null || break
    sleep 0.25
  done
  if kill -0 "$last_tend" 2>/dev/null; then fail "deriba tend runs after the end of the daemon"; fi
fi
[[ ! -e "$state/deriba/deribad.sock" ]] || fail "socket left behind"
if "$deriba" status >/dev/null 2>&1; then fail "status after stop"; fi
ok

step "start --foreground --daemon-log writes only to the log"
log="$state/deriba/deribad.log"
rm -f "$log"
"$deriba" start --foreground --daemon-log </dev/null >"$home/foreground.out" 2>&1 &
foreground=$!
for _ in $(seq 1 40); do "$deriba" status >/dev/null 2>&1 && break; sleep 0.5; done
"$deriba" status >/dev/null 2>&1 || fail "no daemon in the foreground: $(cat "$home/foreground.out")"
[[ -s "$log" ]] || fail "nothing in $log"
[[ ! -s "$home/foreground.out" ]] || fail "output outside the log: $(cat "$home/foreground.out")"
"$deriba" stop >/dev/null || fail "stop of the foreground daemon"
wait "$foreground" || fail "the foreground start exited with $?"
ok

echo "end to end: $pass checks passed"
