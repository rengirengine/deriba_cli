package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serviceEnvironment returns an environment for `deriba start` and the path of its daemon log. The state
// directory exists.
func serviceEnvironment(t *testing.T) (map[string]string, string) {
	t.Helper()
	environment := map[string]string{"HOME": t.TempDir(), "NO_COLOR": "1", "XDG_STATE_HOME": shortStateDirectory(t)}
	stateDirectory := filepath.Join(environment["XDG_STATE_HOME"], "deriba")
	if err := os.MkdirAll(stateDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	return environment, filepath.Join(stateDirectory, "deribad.log")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// If the configuration is missing, launchd starts the service again every 10 seconds. Each start adds a line
// to the daemon log, but no running daemon rotates it.
func TestStartRotatesAFullDaemonLog(t *testing.T) {
	environment, logPath := serviceEnvironment(t)
	earlierLines := strings.Repeat("an earlier line\n", maximumDaemonLogBytes/16+1)
	if err := os.WriteFile(logPath, []byte(earlierLines), 0o600); err != nil {
		t.Fatal(err)
	}
	// Another daemon can still have the log open.
	otherWriter, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer otherWriter.Close()

	for range 2 {
		r := runWithEnvironment(environment, "start", "--foreground", "--daemon-log")
		if r.exitCode != exitFailure {
			t.Fatalf("start without a configuration: %+v", r)
		}
	}
	if _, err := otherWriter.WriteString("a line of the other recorder\n"); err != nil {
		t.Fatal(err)
	}
	log := readFile(t, logPath)
	if len(log) > 10_000 {
		t.Fatalf("the recorder log has %d bytes after the rotation", len(log))
	}
	if strings.Count(log, "deriba: Deriba did not start the recorder, because ") != 2 || !strings.HasSuffix(log, "\na line of the other recorder\n") {
		t.Errorf("the recorder log lacks a line that was written after the rotation:\n%s", log)
	}
	if readFile(t, logPath+".1") != earlierLines {
		t.Errorf("%s.1 does not contain the lines from before the rotation", logPath)
	}
}

// The daemon starts even if its log cannot be rotated. In this test, the rotation fails because a directory
// has the path of the previous log.
func TestStartContinuesWithALogThatCannotBeRotated(t *testing.T) {
	environment, logPath := serviceEnvironment(t)
	writeConfig(t, environment["HOME"], "*** Targets ***\nprobe = ICMP\n+ Loopback\nhost = 127.0.0.1\n")
	environment["DERIBAD"] = writeFakeDaemonProgram(t, "echo 'the recorder ran'\n")
	if err := os.WriteFile(logPath, make([]byte, maximumDaemonLogBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(logPath+".1", 0o700); err != nil {
		t.Fatal(err)
	}

	r := runWithEnvironment(environment, "start", "--foreground", "--daemon-log")
	requireSuccess(t, r)
	newLines := readFile(t, logPath)[maximumDaemonLogBytes+1:]
	want := "deriba: note: Deriba could not move the full log of the recorder to a second file (open " + logPath + ".1: is a directory)\nthe recorder ran\n"
	if newLines != want {
		t.Errorf("the start added these lines to the recorder log:\n%s\nwant:\n%s", newLines, want)
	}
}
