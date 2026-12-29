package main

import (
	"os"
	"strings"
	"testing"
)

// A shell passes an empty HOST for a quoted variable that is not set.
func TestEmptyHostsAreUsageProblems(t *testing.T) {
	for _, commandName := range []string{"ping", "live"} {
		for _, host := range []string{"", " "} {
			r := runCLI(t, t.TempDir(), commandName, "127.0.0.1", host)
			if r.exitCode != exitUsage || !strings.HasPrefix(r.stderr, "deriba: HOST must not be empty. Enter a host name or an IP address\nusage: deriba "+commandName) {
				t.Errorf("deriba %s with the host %q: %+v", commandName, host, r)
			}
		}
	}
}

func TestNobodyCanAnswerThroughTheNullDevice(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isInteractive(&invocation{stdin: null, stdout: null}) {
		t.Error("/dev/null counts as a terminal, so Deriba would wait for an answer")
	}
}
