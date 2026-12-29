#!/bin/sh
# This script is the main process of the container. It creates the starter configuration if the volume does
# not contain a configuration. It then runs the daemon in the foreground and passes its own arguments to
# deriba start, for example --metrics-address.

configuration="${DERIBA_CONFIG:-$HOME/.config/deriba/config}"
if [ ! -f "$configuration" ]; then
	deriba config init
fi

deriba start --foreground "$@" &
daemon=$!
# docker stop sends SIGTERM only to this script. The trap passes the signal to deriba start, which stops
# the daemon and waits, so that the daemon can record that it was stopped.
trap 'kill -TERM "$daemon"' TERM INT
wait "$daemon"
status=$?
# wait returns a status greater than 128 as soon as the trap for a signal has run. deriba start may still be
# waiting for the daemon to exit, so the script waits again after each signal.
while [ "$status" -gt 128 ] && kill -0 "$daemon" 2>/dev/null; do
	wait "$daemon"
	status=$?
done
exit "$status"
