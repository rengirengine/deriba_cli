package repair

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"deriba/internal/system/fakemac"
)

// startHelper runs the helper for a simulated computer until the end of the test.
func startHelper(t *testing.T, mac *fakemac.Mac, change func(*Helper)) *HelperClient {
	t.Helper()
	// The path of a Unix socket is limited to 103 bytes on macOS.
	directory, err := os.MkdirTemp("/tmp", "deriba-helper-test")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "socket")
	listener, err := ListenAsHelper(path)
	if err != nil {
		t.Fatal(err)
	}
	helper := &Helper{
		Engine:       newTestEngine(t, mac),
		CompanyRules: func(context.Context) CompanyRules { return CompanyRules{Level: LevelAlone} },
		MayAsk:       func(uint32) bool { return true },
		PeerOf:       func(*net.UnixConn) (uint32, error) { return 501, nil },
		Log:          t.Logf,
	}
	if change != nil {
		change(helper)
	}
	helper.Engine.Patience = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- helper.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Errorf("the helper ended with the error %v", err)
		}
		_ = os.RemoveAll(directory)
	})
	return &HelperClient{SocketPath: path}
}

func TestHelperRepairs(t *testing.T) {
	mac := &fakemac.Mac{StuckNames: true}
	client := startHelper(t, mac, nil)
	own := newTestEngine(t, mac)
	own.Permission = PermissionOfAdministrator
	crew := NewCrew(own, client.SocketPath)
	if crew.Permission() != PermissionOfRoot {
		t.Fatal("the crew did not find the helper")
	}
	var states []State
	record, err := crew.Perform(t.Context(), ClearNameCache, OriginAsked, func(record Record) { states = append(states, record.State) })
	if err != nil || record.State != StateDone || len(states) != 2 {
		t.Fatalf("got the record %+v, the states %v and the error %v", record, states, err)
	}
	records, err := crew.Records()
	if err != nil || len(records) != 1 || records[0].ID != record.ID {
		t.Errorf("got the records %+v and the error %v, want the one of the helper", records, err)
	}
}

func TestCrewUndoesOnBothSides(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true}
	client := startHelper(t, mac, nil)
	own := newTestEngine(t, mac)
	own.Permission = PermissionOfAdministrator
	crew := NewCrew(own, client.SocketPath)
	_, err := crew.Undo(t.Context(), "", ignore)
	if !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("got the error %v, want ErrNothingToUndo", err)
	}
	_, err = crew.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	record, err := crew.Undo(t.Context(), "", ignore)
	if err != nil || record.State != StateUndone || len(mac.TypedNameServers) != 0 {
		t.Errorf("got the record %+v and the error %v", record, err)
	}
	mac.Set(func(mac *fakemac.Mac) { mac.BrokenNameServer, mac.VPNIsConnected, mac.VPNIsBroken = false, true, true })
	_, err = crew.Perform(t.Context(), DisconnectVPN, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	if records, _ := own.Records(); len(records) != 1 {
		t.Error("the helper disconnected the VPN, but this belongs to the session of the user")
	}
	record, err = crew.Undo(t.Context(), "", ignore)
	if err != nil || record.Repair != DisconnectVPN || !mac.VPNIsConnected {
		t.Errorf("got the record %+v and the error %v", record, err)
	}
}

// If the user presses Ctrl-C or the client exits, the helper must stop and undo the repair.
func TestAnInterruptedRepairOfTheHelperIsTakenBack(t *testing.T) {
	interruptions := map[string]func(t *testing.T, client *HelperClient){
		"the user stops the command": func(t *testing.T, client *HelperClient) {
			own := newTestEngine(t, &fakemac.Mac{})
			own.Permission = PermissionOfAdministrator
			ctx, cancel := context.WithCancel(t.Context())
			record, err := NewCrew(own, client.SocketPath).Perform(ctx, ChangeNameServer, OriginAsked, func(Record) { cancel() })
			if err != nil || record.State != StateUndone || record.Reason != ReasonInterrupted {
				t.Errorf("got the record %+v and the error %v", record, err)
			}
		},
		"the client is killed": func(t *testing.T, client *HelperClient) {
			connection, err := client.connect()
			if err != nil {
				t.Fatal(err)
			}
			err = json.NewEncoder(connection).Encode(helperRequest{Kind: requestRepair, Repair: ChangeNameServer, Origin: OriginAsked})
			var answer helperAnswer
			err = errors.Join(err, json.NewDecoder(connection).Decode(&answer), connection.Close())
			if err != nil || answer.Record == nil {
				t.Fatalf("got the answer %+v and the error %v", answer, err)
			}
		},
	}
	for name, interrupt := range interruptions {
		t.Run(name, func(t *testing.T) {
			// This repair does not solve the problem, so the check takes a minute.
			mac := &fakemac.Mac{BrokenNameServer: true, StuckNames: true}
			client := startHelper(t, mac, func(helper *Helper) { helper.Engine.Now, helper.Engine.Pause = time.Now, pause })
			interrupt(t, client)
			deadline := time.Now().Add(20 * time.Second)
			for {
				var last Record
				_, err := client.send(t.Context(), helperRequest{Kind: requestRecords}, func(record Record) { last = record })
				if err != nil {
					t.Fatal(err)
				}
				if last.State == StateUndone {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the repair goes on: %+v", last)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if len(mac.TypedNameServers) != 0 {
				t.Errorf("the servers are still %v", mac.TypedNameServers)
			}
		})
	}
}

func TestTheHelperIsSilentAboutALook(t *testing.T) {
	requirePeers(t)
	lines := make(chan string, 10)
	client := startHelper(t, &fakemac.Mac{}, func(helper *Helper) {
		helper.PeerOf = PeerOf
		helper.Log = func(format string, values ...any) { lines <- fmt.Sprintf(format, values...) }
	})
	for range 5 {
		if !client.IsRunning() {
			t.Fatal("the helper does not run")
		}
	}
	_, err := client.send(t.Context(), helperRequest{Kind: "run"}, ignore)
	if err == nil || len(lines) != 1 {
		t.Errorf("the log has %d lines, want only the one about the unknown request (%v)", len(lines), err)
	}
}

func TestHelperRefuses(t *testing.T) {
	company := func(level Level, never ...ID) func(*Helper) {
		return func(helper *Helper) {
			helper.CompanyRules = func(context.Context) CompanyRules {
				return CompanyRules{IsManaged: true, Level: level, Never: never}
			}
		}
	}
	tests := map[string]struct {
		change  func(*Helper)
		request helperRequest
		// want is nil if any error is accepted.
		want error
	}{
		"an unknown repair":     {nil, helperRequest{Kind: requestRepair, Repair: "rm -rf /", Origin: OriginAsked}, ErrUnknown},
		"a computer that works": {nil, helperRequest{Kind: requestRepair, Repair: RestartWiFi, Origin: OriginAsked}, ErrNotNeeded},
		"only advice":           {company(LevelAdvise), helperRequest{Kind: requestRepair, Repair: ClearNameCache, Origin: OriginAsked}, ErrForbidden},
		"never this":            {company(LevelAlone, ClearNameCache), helperRequest{Kind: requestRepair, Repair: ClearNameCache, Origin: OriginAsked}, ErrForbidden},
		"never alone":           {company(LevelAsk), helperRequest{Kind: requestRepair, Repair: ClearNameCache, Origin: OriginAlone}, ErrForbidden},
		"a pause": {func(helper *Helper) {
			helper.CompanyRules = func(context.Context) CompanyRules {
				return CompanyRules{IsManaged: true, Level: LevelAlone, PausedUntilUnixSeconds: 1 << 40}
			}
		}, helperRequest{Kind: requestRepair, Repair: ClearNameCache, Origin: OriginAlone}, ErrForbidden},
		"the work of a user": {nil, helperRequest{Kind: requestRepair, Repair: DisconnectVPN, Origin: OriginAsked}, ErrOfUser},
		"no undo":            {nil, helperRequest{Kind: requestUndo, RecordID: "../../etc/passwd"}, ErrNothingToUndo},
		"another user":       {func(helper *Helper) { helper.MayAsk = func(uint32) bool { return false } }, helperRequest{Kind: requestRecords}, nil},
		"another word":       {nil, helperRequest{Kind: "run"}, nil},
		"no origin":          {nil, helperRequest{Kind: requestRepair, Repair: ClearNameCache}, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			mac := &fakemac.Mac{StuckNames: true}
			client := startHelper(t, mac, test.change)
			_, err := client.send(t.Context(), test.request, ignore)
			isWanted := test.want == nil || errors.Is(err, test.want) || err != nil && err.Error() == test.want.Error()
			if err == nil || !isWanted {
				t.Errorf("got the error %v, want %v", err, test.want)
			}
			if changes := mac.ChangeCommands(); len(changes) > 0 {
				t.Errorf("the computer was changed: %q", changes)
			}
		})
	}
}

func TestHelperLimits(t *testing.T) {
	mac := &fakemac.Mac{StuckNames: true}
	client := startHelper(t, mac, nil)
	count := 0
	for {
		_, err := client.send(t.Context(), helperRequest{Kind: requestRepair, Repair: ClearNameCache, Origin: OriginAlone}, ignore)
		if errors.Is(err, ErrTooMany) {
			break
		}
		if err != nil || count > 10 {
			t.Fatalf("got the error %v after %d repairs", err, count)
		}
		count++
		mac.Set(func(mac *fakemac.Mac) { mac.StuckNames = true })
	}
	if count != MostAlonePerDay {
		t.Errorf("the helper repaired %d times alone, want %d", count, MostAlonePerDay)
	}
}

func TestHelperSurvivesNonsense(t *testing.T) {
	client := startHelper(t, &fakemac.Mac{}, nil)
	for _, text := range []string{"\n", "{\n", strings.Repeat("a", 5000) + "\n"} {
		connection, err := client.connect()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = connection.Write([]byte(text))
		_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))
		var answer helperAnswer
		// The helper can close the connection before it has read a long line completely.
		if json.NewDecoder(connection).Decode(&answer) == nil && answer.Message == "" {
			t.Errorf("the helper accepted %.10q", text)
		}
		_ = connection.Close()
	}
	if !client.IsRunning() {
		t.Error("the helper does not run anymore")
	}
}

func TestAClientCannotFillTheHelper(t *testing.T) {
	lines := 0
	var mutex sync.Mutex
	client := startHelper(t, &fakemac.Mac{}, func(helper *Helper) {
		helper.MayAsk = func(uint32) bool { return false }
		helper.Log = func(string, ...any) {
			mutex.Lock()
			defer mutex.Unlock()
			lines++
		}
	})
	for range mostLinesPerHour + 50 {
		_, _ = client.send(t.Context(), helperRequest{Kind: requestRecords}, ignore)
	}
	mutex.Lock()
	if lines != mostLinesPerHour {
		t.Errorf("the log has %d lines, want %d", lines, mostLinesPerHour)
	}
	mutex.Unlock()

	patient := startHelper(t, &fakemac.Mac{}, nil)
	var open []net.Conn
	for range mostConnections {
		connection, err := patient.connect()
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, connection)
	}
	// Wait until the helper has accepted the connections. It then closes the next one immediately.
	time.Sleep(100 * time.Millisecond)
	_, err := patient.send(t.Context(), helperRequest{Kind: requestRecords}, ignore)
	if err == nil {
		t.Error("the helper serves more clients than it can")
	}
	for _, connection := range open {
		_ = connection.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for err != nil && time.Now().Before(deadline) {
		_, err = patient.send(t.Context(), helperRequest{Kind: requestRecords}, ignore)
	}
	if err != nil {
		t.Errorf("the helper does not come back: %v", err)
	}
}

func TestTheHelperEndsWithItsSocket(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "deriba-helper-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	listener, err := ListenAsHelper(filepath.Join(directory, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	engine := newTestEngine(t, &fakemac.Mac{})
	engine.Pause = pause
	helper := &Helper{Engine: engine, Log: t.Logf}
	ended := make(chan error, 1)
	go func() { ended <- helper.Serve(t.Context(), listener) }()
	_ = listener.Close()
	select {
	case err = <-ended:
		if err == nil {
			t.Error("launchd does not hear about the broken socket")
		}
	case <-time.After(5 * time.Second):
		t.Error("the helper runs on without its socket")
	}
}

// Otherwise, the late removal of the file could delete the socket of the next helper.
func TestTheSocketIsGoneWhenTheHelperEnds(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "deriba-helper-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	path := filepath.Join(directory, "socket")
	helper := &Helper{Engine: newTestEngine(t, &fakemac.Mac{}), Log: t.Logf}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 200 {
		listener, err := ListenAsHelper(path)
		if err != nil {
			t.Fatal(err)
		}
		// This connection waits for the helper at the moment of its end.
		connection, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		err = helper.Serve(ctx, listener)
		if err != nil {
			t.Fatal(err)
		}
		_, err = os.Lstat(path)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the socket still exists (%v)", err)
		}
		// The helper must also close the connection. Otherwise, the client waits for a response.
		_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = connection.Read(make([]byte, 1))
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("the helper did not close the waiting connection")
		}
		_ = connection.Close()
	}
}

func requirePeers(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the helper is available only on macOS")
	}
}

func TestPeerOf(t *testing.T) {
	requirePeers(t)
	client := startHelper(t, &fakemac.Mac{}, func(helper *Helper) {
		helper.PeerOf = PeerOf
		helper.MayAsk = func(userID uint32) bool { return int(userID) == os.Getuid() }
	})
	_, err := client.send(t.Context(), helperRequest{Kind: requestRecords}, ignore)
	if err != nil {
		t.Errorf("the helper did not recognize this user: %v", err)
	}
	if MayAsk(uint32(1 << 30)) {
		t.Error("an unknown user may use the helper")
	}
	if !MayAsk(0) {
		t.Error("root may not use the helper")
	}
}
