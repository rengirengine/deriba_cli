package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// countTending counts the background processes that Deriba would start. It does not start them.
func countTending(t *testing.T) *int {
	t.Helper()
	old := startTending
	t.Cleanup(func() { startTending = old })
	count := 0
	startTending = func(*invocation) error {
		count++
		return nil
	}
	return &count
}

func TestATemporaryRepairEndsWithoutADaemon(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	count := countTending(t)
	requireSuccess(t, runCLI(t, home, "fix"))
	if *count != 1 {
		t.Fatalf("fix started %d processes for a temporary repair, want 1", *count)
	}
	// The DNS server of the router responds again.
	mac.Set(func(mac *fakemac.Mac) { mac.BrokenNameServer = false })
	requireSuccess(t, runCLI(t, home, "tend", "--until-done"))
	if len(mac.TypedNameServers) != 0 {
		t.Errorf("the servers are still %v", mac.TypedNameServers)
	}
	mac.Set(func(mac *fakemac.Mac) { mac.IsStuck = true })
	requireSuccess(t, runCLI(t, home, "fix"))
	if *count != 1 {
		t.Error("fix started a process for a repair that is finished")
	}
}

// writeInterruptedRestart creates the state after a power failure during a restart of the Wi-Fi. The Wi-Fi
// was turned off and has not been turned on again.
func writeInterruptedRestart(t *testing.T, stateDirectory string) *fakemac.Mac {
	t.Helper()
	directory := filepath.Join(stateDirectory, "repairs")
	err := os.MkdirAll(directory, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf(`{"record_id": "20261226T080000-restart_wifi", "repair": "restart_wifi", "state": "working", "origin": "asked",
		"saved": {"service": "Wi-Fi", "device": "en0", "router": "192.168.1.1"}, "started_unix_seconds": %d}`, time.Now().Unix()-3600)
	err = os.WriteFile(filepath.Join(directory, "20261226T080000-restart_wifi.json"), []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	return &fakemac.Mac{WiFiIsOff: true}
}

func TestEachCommandTakesBackAnInterruptedRepair(t *testing.T) {
	for _, arguments := range [][]string{{}, {"--json"}, {"fix"}, {"fix", "restart_wifi"}, {"undo"}, {"ask", "what did I allow?"}, {"log"}} {
		t.Run(strings.Join(arguments, " "), func(t *testing.T) {
			home := t.TempDir()
			mac := writeInterruptedRestart(t, filepath.Join(home, ".local/state/deriba"))
			useFakeMac(t, mac, repair.PermissionOfAdministrator)
			result := runCLI(t, home, arguments...)
			if mac.WiFiIsOff {
				t.Errorf("the Wi-Fi is still off: %+v", result)
			}
			if result = runCLI(t, home); strings.Contains(result.stdout, "Deriba is restarting Wi-Fi.") {
				t.Errorf("the card never ends: %s", result.stdout)
			}
		})
	}
}

func TestTheClaudeAppTakesBackAnInterruptedRepair(t *testing.T) {
	home := t.TempDir()
	mac := writeInterruptedRestart(t, filepath.Join(home, ".local/state/deriba"))
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	text, isError := connectToMCP(t, home)("get_card", map[string]any{})
	if isError || mac.WiFiIsOff || strings.Contains(text, "Deriba is restarting Wi-Fi.") {
		t.Errorf("the Wi-Fi is off: %v, and the Claude app reads %s", mac.WiFiIsOff, text)
	}
}

func TestACommandLeavesARunningRepairAlone(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, ".local/state/deriba")
	mac := writeInterruptedRestart(t, state)
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	lock, err := os.Create(filepath.Join(state, "repairs", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	result := runCLI(t, home)
	if !mac.WiFiIsOff || !strings.Contains(result.stdout, "Deriba is restarting Wi-Fi.") {
		t.Errorf("the command took back a repair that is running: %+v", result)
	}
}

// The background process of `deriba fix` does not survive a restart of the Mac. Therefore, each command must
// start it again.
func TestEachCommandLetsTheDetourEnd(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfAdministrator)
	requireSuccess(t, runCLI(t, home, "fix"))
	count := countTending(t)
	commands := [][]string{{}, {"--json"}, {"fix"}, {"ask", "what did I allow?"}, {"log"}}
	for index, arguments := range commands {
		requireSuccess(t, runCLI(t, home, arguments...))
		if *count != index+1 {
			t.Errorf("deriba %q started %d processes, want 1", arguments, *count-index)
		}
	}
	// The app reads the card every few seconds. While one process is running, no other process must be started.
	release, err := openTestDesk(t, home).crew.Own.LockTending()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	requireSuccess(t, runCLI(t, home, "--json"))
	if *count != len(commands) {
		t.Error("a second process waits for the end of the detour")
	}
	requireSuccess(t, runCLI(t, home, "tend", "--until-done"))
}

func TestAnUndoInTheBoxIsTriedAgain(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{VPNIsConnected: true, VPNIsBroken: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	requireSuccess(t, runCLI(t, home, "fix"))
	count := countTending(t)
	mac.Set(func(mac *fakemac.Mac) { mac.Refusal = errors.New("scutil: busy") })
	result := runCLI(t, home, "ask", "undo")
	if result.exitCode == exitSuccess || *count != 1 {
		t.Errorf("got the result %+v and %d processes, want an error and one process", result, *count)
	}
}

func TestDamagedRulesAllowNoRepair(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	requireSuccess(t, runCLI(t, home, "ask", "never use the dns"))
	path := filepath.Join(home, ".config", "deriba", nameOfRules)
	for _, damaged := range []string{`{"never": ["change_name_server"`, ``, `{"never": "change_name_server"}`} {
		err := os.WriteFile(path, []byte(damaged), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		fixed, talked := runCLI(t, home, "fix"), talkTo(t, home, "y\n")
		if len(mac.ChangeCommands()) > 0 || fixed.exitCode == exitSuccess || talked.exitCode == exitSuccess {
			t.Errorf("%q: Deriba ran %q. The results are %+v and %+v", damaged, mac.ChangeCommands(), fixed, talked)
		}
		requireContains(t, fixed.stderr, "the file "+path+" with your rules for repairs is damaged")
	}
}

func TestTheRecorderOfTheUserEndsTheDetour(t *testing.T) {
	daemon := startFakeDaemon(t)
	mac := &fakemac.Mac{BrokenNameServer: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	count := countTending(t)
	requireSuccess(t, daemon.run(t, "fix"))
	requireSuccess(t, daemon.run(t))
	if *count != 0 {
		t.Errorf("Deriba started %d processes next to the recorder", *count)
	}

	// The recorder for all users has its own account and does not end the repairs of a user.
	desk := openTestDesk(t, daemon.environment["HOME"])
	desk.invocation.paths.DaemonSocket.Path = daemon.socket
	_, err := desk.crew.Perform(t.Context(), repair.ChangeNameServer, repair.OriginAsked, func(repair.Record) {})
	if err == nil {
		t.Fatal("the servers are already changed")
	}
	mac.Set(func(mac *fakemac.Mac) { mac.TypedNameServers = nil })
	_, err = desk.crew.Perform(t.Context(), repair.ChangeNameServer, repair.OriginAsked, func(repair.Record) {})
	if err != nil {
		t.Fatal(err)
	}
	desk.invocation.paths.StateDirectory.Path = filepath.Dir(daemon.socket)
	err = desk.tendWithoutDaemon()
	if err != nil || *count != 1 {
		t.Errorf("Deriba started %d processes next to the recorder for all users, want 1 (%v)", *count, err)
	}
}

func TestADetourEndsAfterDeribaStop(t *testing.T) {
	daemon := startFakeDaemon(t)
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfAdministrator)
	count := countTending(t)
	requireSuccess(t, daemon.run(t, "fix"))
	result := daemon.run(t, "stop")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Your Mac still uses the settings of a temporary repair.")
	if *count != 1 {
		t.Errorf("deriba stop started %d processes, want 1", *count)
	}
	requireSuccess(t, daemon.run(t, "undo"))
	daemon.listen(t)
	*count = 0
	result = daemon.run(t, "stop")
	if strings.Contains(result.stdout, "temporary repair") || *count != 0 {
		t.Errorf("deriba stop speaks about a repair that is over: %s", result.stdout)
	}
}

func TestADetourEndsAfterTheServiceIsRemoved(t *testing.T) {
	daemon := newFakeDaemon(t, fakeStatus)
	useFakeMac(t, &fakemac.Mac{BrokenNameServer: true}, repair.PermissionOfAdministrator)
	requireSuccess(t, daemon.run(t, "fix"))
	count := countTending(t)
	installFakeServiceManager(t, daemon).loaded = true
	result := daemon.run(t, "service", "uninstall")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "Your Mac still uses the settings of a temporary repair.")
	if *count != 1 {
		t.Errorf("deriba service uninstall started %d processes, want 1", *count)
	}
}

func TestTheCardSaysWhatIsLeftToDo(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{VPNIsConnected: true, VPNIsBroken: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	requireSuccess(t, runCLI(t, home, "fix"))
	mac.Set(func(mac *fakemac.Mac) { mac.Refusal = errors.New("scutil: No service") })
	result := runCLI(t, home, "undo")
	requireContains(t, result.stderr, "Deriba could not restore the previous setting and will try again")
	if result.exitCode != exitFailure {
		t.Errorf("got the exit code %d although the VPN is not back", result.exitCode)
	}
	requireSuccess(t, runCLI(t, home, "tend", "--until-done"))

	const leftToDo = "Deriba could not connect the VPN again. Connect the VPN in its app or in System Settings, under VPN."
	result = runCLI(t, home)
	requireSuccess(t, result)
	requireContains(t, result.stdout, leftToDo)
	requireContains(t, runCLI(t, home, "--json").stdout, leftToDo, `"state": "undone"`)
	requireContains(t, runCLI(t, home, "log").stdout, "Deriba disconnected the VPN. "+leftToDo)
}

// `deriba mcp` runs for days and can start many of these processes.
func TestAnEndedProcessDoesNotStayInTheProcessTable(t *testing.T) {
	err := startTendingProcess(&invocation{executable: "/usr/bin/true"})
	if err != nil {
		t.Fatal(err)
	}
	var children []string
	for range 100 {
		output, err := exec.Command("ps", "-A", "-o", "ppid=,stat=,comm=").Output()
		if err != nil {
			t.Fatal(err)
		}
		children = nil
		for line := range strings.Lines(string(output)) {
			fields := strings.Fields(line)
			isChild := len(fields) > 2 && fields[0] == strconv.Itoa(os.Getpid())
			if isChild && (strings.HasPrefix(fields[1], "Z") || strings.HasSuffix(fields[2], "true")) {
				children = append(children, line)
			}
		}
		if len(children) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("the ended process is still in the process table: %q", children)
}

func TestTendEndsWithItsInput(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	start := time.Now()
	requireSuccess(t, runCLI(t, home, "tend"))
	if time.Since(start) > 10*time.Second {
		t.Error("the command did not end with its standard input")
	}
	path := filepath.Join(home, ".config", "deriba", "repairs.json")
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte("{"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	result := runCLI(t, home, "tend")
	requireSuccess(t, result)
	requireContains(t, result.stderr, "with your rules for repairs is damaged")
}

// The computer does not have a network while the Wi-Fi restarts. This period is part of the outage that the
// repair ended. It must not be listed as a separate problem.
func TestOutagesBelongToTheirRepair(t *testing.T) {
	start := startOfMeasurements()
	seconds := func(first float64, last float64) testPeriod { return minutesAfter(start, first/60, last/60) }
	repairEvent := func(first int, last int) map[string]any {
		return loggedEventAt(start.Add(time.Duration(last+5)*time.Second), "repair", "The Wi-Fi was stuck.", map[string]any{
			"started_at_unix_seconds": start.Unix() + int64(first), "ended_at_unix_seconds": start.Unix() + int64(last),
			"repair": "restart_wifi", "state": "done",
		})
	}
	cases := []struct {
		name       string
		hasProblem bool
		events     []map[string]any
		want       []wantedIncident
	}{
		{
			"without the event", true, nil,
			[]wantedIncident{
				{outage.Outage, 600, 720, 120, diagnosis.LocationWiFi},
				{outage.NotConnected, 720, 732, 0, diagnosis.LocationNotConnected},
			},
		},
		{
			"a repair of an outage", true,
			[]map[string]any{repairEvent(720, 740)},
			[]wantedIncident{{outage.Outage, 600, 732, 132, diagnosis.LocationWiFi}},
		},
		{"a repair without an outage", false, []map[string]any{repairEvent(720, 740)}, nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			computer := computerAtHome(start)
			if testCase.hasProblem {
				computer.loseInternet(600, 720)
				computer.loseRouter(600, 720)
			}
			computer.disconnectIn(seconds(720, 732))
			home := computer.install(t)
			writeEvents(t, home, testCase.events...)
			document := readOutages(t, home, computer.start, computer.end)
			requireIncidents(t, document, start, testCase.want)
			if testCase.hasProblem && testCase.events != nil {
				kinds := []string{}
				for _, mark := range document.Incidents[0].Marks {
					kinds = append(kinds, string(mark.Kind))
				}
				if !slices.Contains(kinds, "repair") {
					t.Errorf("the outage has the marks %v, want the repair", kinds)
				}
			}
		})
	}
}
