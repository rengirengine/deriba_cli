package watch

import (
	"context"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// testWatch is a watcher for a fake Mac. Its clock advances only during pauses.
type testWatch struct {
	*Watcher
	mac    *fakemac.Mac
	rules  repair.Rules
	now    time.Time
	events []string
	// atSecond contains changes to the fake Mac by the number of seconds after the start.
	atSecond map[int]func()
	stop     context.CancelFunc
	end      time.Time
}

func newTestWatch(t *testing.T, mac *fakemac.Mac) *testWatch {
	t.Helper()
	directory := t.TempDir()
	rules, err := repair.ReadRules(filepath.Join(directory, "repairs.json"), repair.CompanyRules{Level: repair.LevelAlone})
	if err != nil {
		t.Fatal(err)
	}
	isAllowed := true
	rules.HarmlessAlone = &isAllowed
	watch := &testWatch{
		mac: mac, now: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
		rules: rules, atSecond: map[int]func(){}, stop: func() {},
	}
	start := watch.now
	engine := &repair.Engine{
		Runner: mac, Checker: mac, Directory: filepath.Join(directory, "repairs"), Permission: repair.PermissionOfRoot,
		Now: func() time.Time { return watch.now },
		Pause: func(ctx context.Context, duration time.Duration) error {
			for range int(duration / time.Second) {
				watch.now = watch.now.Add(time.Second)
				change := watch.atSecond[int(watch.now.Sub(start).Seconds())]
				if change != nil {
					change()
				}
			}
			if !watch.now.Before(watch.end) {
				watch.stop()
			}
			return ctx.Err()
		},
	}
	logbook := &Logbook{Path: filepath.Join(directory, "logged.json"), Send: func(description string, _ map[string]any) error {
		watch.events = append(watch.events, description)
		return nil
	}}
	watch.Watcher = New(&repair.Crew{Own: engine},
		func(context.Context) (repair.Rules, error) { return watch.rules, nil }, logbook,
		func(err error) { t.Errorf("the watcher reports: %v", err) })
	watch.ReceivedBytes = func(context.Context, string, time.Duration) float64 { return 0 }
	return watch
}

// runFor runs the watcher until the fake clock has advanced by duration.
func (watch *testWatch) runFor(t *testing.T, duration time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watch.stop, watch.end = cancel, watch.now.Add(duration)
	watch.Run(ctx)
}

const restarts = "networksetup -setairportpower en0 off"

func (watch *testWatch) countRestarts() int {
	return strings.Count(strings.Join(watch.mac.ChangeCommands(), "\n"), restarts)
}

func TestTheWatcherRestartsAStuckWiFiAfterAMinute(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{IsStuck: true})
	watch.runFor(t, 50*time.Second)
	if watch.countRestarts() != 0 {
		t.Fatal("the watcher did not wait for a minute")
	}
	watch.runFor(t, 40*time.Second)
	if watch.countRestarts() != 1 {
		t.Fatalf("the watcher ran %v, want one restart", watch.mac.ChangeCommands())
	}
	watch.runFor(t, time.Minute)
	if len(watch.events) != 1 || !strings.Contains(watch.events[0], "restarted Wi-Fi. The connection returned after ") {
		t.Errorf("the events are %q", watch.events)
	}
}

func TestTheWatcherLeavesTheComputerAlone(t *testing.T) {
	isForbidden := false
	cases := []struct {
		name   string
		mac    fakemac.Mac
		change func(watch *testWatch)
	}{
		{"the connection works", fakemac.Mac{}, func(*testWatch) {}},
		{"the provider is down", fakemac.Mac{ProviderIsDown: true}, func(*testWatch) {}},
		{"the Wi-Fi is off", fakemac.Mac{WiFiIsOff: true}, func(*testWatch) {}},
		{"a VPN fails", fakemac.Mac{VPNIsConnected: true, VPNIsBroken: true}, func(*testWatch) {}},
		{"the repair needs a question", fakemac.Mac{BrokenNameServer: true}, func(*testWatch) {}},
		{"only IPv6 fails, and this needs a question", fakemac.Mac{BrokenIPv6: true}, func(*testWatch) {}},
		{"somebody is in a call", fakemac.Mac{IsStuck: true, UsesMicrophone: true}, func(*testWatch) {}},
		{
			"somebody works over SSH",
			fakemac.Mac{IsStuck: true, OpenConnections: "tcp4  0  0  192.168.1.50.22  192.168.1.7.51000  ESTABLISHED\n"},
			func(*testWatch) {},
		},
		{"macOS sleeps", fakemac.Mac{IsStuck: true, IsHalfAwake: true}, func(*testWatch) {}},
		{"data arrives", fakemac.Mac{IsStuck: true}, func(watch *testWatch) {
			watch.ReceivedBytes = func(context.Context, string, time.Duration) float64 { return 50_000 }
		}},
		{"the counters are unknown", fakemac.Mac{IsStuck: true}, func(watch *testWatch) {
			watch.ReceivedBytes = func(context.Context, string, time.Duration) float64 { return math.NaN() }
		}},
		{"nobody answered the question", fakemac.Mac{IsStuck: true}, func(watch *testWatch) { watch.rules.HarmlessAlone = nil }},
		{"the user said no", fakemac.Mac{IsStuck: true}, func(watch *testWatch) { watch.rules.HarmlessAlone = &isForbidden }},
		{"there is a pause", fakemac.Mac{IsStuck: true}, func(watch *testWatch) {
			watch.rules.PausedUntilUnixSeconds = watch.now.Add(time.Hour).Unix()
		}},
		{"the connection recovers after 50 seconds", fakemac.Mac{IsStuck: true}, func(watch *testWatch) {
			watch.atSecond[50] = func() { watch.mac.Set(func(mac *fakemac.Mac) { mac.IsStuck = false }) }
		}},
	}
	for index := range cases {
		testCase := &cases[index]
		t.Run(testCase.name, func(t *testing.T) {
			watch := newTestWatch(t, &testCase.mac)
			testCase.change(watch)
			watch.runFor(t, 5*time.Minute)
			if commands := watch.mac.ChangeCommands(); len(commands) != 0 {
				t.Errorf("the watcher ran %v", commands)
			}
		})
	}
}

func TestTheWatcherTriesOncePerProblemAndThreeTimesADay(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{IsStuck: true, StaysStuck: true})
	watch.runFor(t, 30*time.Minute)
	if watch.countRestarts() != 1 {
		t.Fatalf("the watcher restarted the Wi-Fi %d times for one problem", watch.countRestarts())
	}
	for range 4 {
		watch.mac.Set(func(mac *fakemac.Mac) { mac.IsStuck, mac.StaysStuck = false, false })
		watch.runFor(t, 20*time.Minute)
		watch.mac.Set(func(mac *fakemac.Mac) { mac.IsStuck = true })
		watch.runFor(t, 20*time.Minute)
	}
	if watch.countRestarts() != 3 {
		t.Errorf("the watcher restarted the Wi-Fi %d times in a day, want 3", watch.countRestarts())
	}
}

func TestTheWatcherTriesTheNextRepairOfTheSameProblem(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{NeedsNewAddress: true, StaysStuck: true})
	watch.runFor(t, 30*time.Minute)
	records, err := watch.Crew.Records()
	if err != nil {
		t.Fatal(err)
	}
	var tried []repair.ID
	for _, record := range slices.Backward(records) {
		tried = append(tried, record.Repair)
	}
	if want := []repair.ID{repair.RenewAddress, repair.RestartWiFi}; !slices.Equal(tried, want) {
		t.Errorf("the watcher ran %v, want %v", tried, want)
	}
}

func TestARepairThatCouldNotStartIsTriedAgain(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{IsStuck: true})
	watch.Report = func(err error) {
		if !errors.Is(err, repair.ErrBusy) {
			t.Errorf("the watcher reports: %v", err)
		}
	}
	// Simulate a repair by another process.
	directory := watch.Crew.Own.Directory
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(directory, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	watch.runFor(t, 3*time.Minute)
	if watch.countRestarts() != 0 {
		t.Fatal("the watcher restarted the Wi-Fi during another repair")
	}
	_ = lock.Close()
	watch.runFor(t, 5*time.Minute)
	if watch.countRestarts() != 1 {
		t.Errorf("the watcher restarted the Wi-Fi %d times after the other repair, want once", watch.countRestarts())
	}
}

func TestTheWatcherMakesTheDetoursThatTheUserAllowed(t *testing.T) {
	for id, mac := range map[repair.ID]*fakemac.Mac{
		repair.TurnOffIPv6:      {BrokenIPv6: true},
		repair.ChangeNameServer: {BrokenNameServer: true},
	} {
		t.Run(string(id), func(t *testing.T) {
			watch := newTestWatch(t, mac)
			watch.rules.DecideAlone(id, true)
			watch.runFor(t, 5*time.Minute)
			records, err := watch.Crew.Records()
			if err != nil || len(records) != 1 || !records[0].IsDetour() || records[0].Repair != id {
				t.Fatalf("got the records %+v and the error %v, want the detour", records, err)
			}
			_, err = watch.Crew.Undo(t.Context(), "", func(repair.Record) {})
			if err != nil {
				t.Fatal(err)
			}
			count := len(mac.ChangeCommands())
			watch.runFor(t, 20*time.Hour)
			if commands := mac.ChangeCommands(); len(commands) != count {
				t.Errorf("Deriba repeats what the user took back: %q", commands[count:])
			}
			watch.runFor(t, 5*time.Hour)
			if len(mac.ChangeCommands()) == count {
				t.Error("Deriba does not repair the problem of the next day")
			}
		})
	}
}

// The waiting time must start again if a different problem occurs.
func TestTheWatcherWaitsAfterAnotherProblem(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{BrokenIPv6: true})
	watch.runFor(t, 10*time.Minute)
	watch.mac.Set(func(mac *fakemac.Mac) { mac.IsStuck = true })
	watch.runFor(t, 50*time.Second)
	if watch.countRestarts() != 0 {
		t.Error("the watcher did not wait for a minute")
	}
	watch.runFor(t, 40*time.Second)
	if watch.countRestarts() != 1 {
		t.Error("the watcher did not repair the second problem")
	}
}

// startHelper starts a helper with root permission for the fake Mac. stop ends it.
func (watch *testWatch) startHelper(t *testing.T, socket string, records string) (stop func()) {
	t.Helper()
	listener, err := repair.ListenAsHelper(socket)
	if err != nil {
		t.Fatal(err)
	}
	now := watch.now
	helper := &repair.Helper{
		Engine: &repair.Engine{
			Runner: watch.mac, Checker: watch.mac, Directory: records, Permission: repair.PermissionOfRoot,
			Now:   func() time.Time { return now },
			Pause: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		},
		CompanyRules: func(context.Context) repair.CompanyRules { return repair.CompanyRules{Level: repair.LevelAlone} },
		MayAsk:       func(uint32) bool { return true }, PeerOf: func(*net.UnixConn) (uint32, error) { return 501, nil }, Log: t.Logf,
	}
	ctx, cancel := context.WithCancel(context.Background())
	hasEnded := make(chan error, 1)
	go func() { hasEnded <- helper.Serve(ctx, listener) }()
	return func() {
		cancel()
		if err := <-hasEnded; err != nil {
			t.Error(err)
		}
	}
}

// shortSocket returns a short path, because macOS limits socket paths to 103 bytes. Paths in t.TempDir can
// exceed this limit.
func shortSocket(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "deriba-watch-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	return filepath.Join(directory, "socket")
}

func TestTheWatcherNoticesTheHelper(t *testing.T) {
	socket := shortSocket(t)
	watch := newTestWatch(t, &fakemac.Mac{StuckNames: true})
	watch.Crew.Own.Permission = repair.PermissionOfAdministrator
	watch.Crew = repair.NewCrew(watch.Crew.Own, socket)
	watch.runFor(t, 5*time.Minute)
	if commands := watch.mac.ChangeCommands(); len(commands) != 0 {
		t.Fatalf("the watcher ran %q without the helper", commands)
	}

	stop := watch.startHelper(t, socket, t.TempDir())
	watch.runFor(t, time.Minute)
	stop()
	if len(watch.events) != 1 || watch.mac.StuckNames {
		t.Errorf("the watcher does not use the new helper: the events are %q", watch.events)
	}

	// The watcher must continue without the helper and must not report an error.
	watch.mac.Set(func(mac *fakemac.Mac) { mac.IsStuck = true })
	watch.runFor(t, 3*time.Minute)
	if watch.countRestarts() != 1 {
		t.Errorf("the watcher ran %q after the end of the helper", watch.mac.ChangeCommands())
	}
}

// afterSleep returns a time as time.Now does after a sleep, during which the monotonic clock was stopped.
func afterSleep(earlier time.Time, duration time.Duration) time.Time {
	later := earlier.Add(duration)
	type layout struct {
		wall     uint64
		steady   int64
		location *time.Location
	}
	(*layout)(unsafe.Pointer(&later)).steady -= int64(duration) //nolint:gosec // No function of Go can make such a time.
	return later
}

func TestTheWatcherNoticesASleepOnTheRealClock(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{IsStuck: true})
	watch.now = time.Now()
	watch.runFor(t, 40*time.Second)
	awake := afterSleep(watch.now, 8*time.Hour)
	if awake.Sub(watch.now) != 0 || awake.Round(0).Sub(watch.now.Round(0)) != 8*time.Hour {
		t.Fatal("the test does not know the layout of a time any more")
	}
	watch.now = awake
	watch.runFor(t, 40*time.Second)
	if watch.countRestarts() != 0 {
		t.Error("the watcher counted the time before the sleep as a part of the problem")
	}
}

func TestTheWatcherWaitsForAnotherMinuteAfterSleep(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{IsStuck: true})
	watch.runFor(t, 40*time.Second)
	watch.now = watch.now.Add(8 * time.Hour)
	watch.runFor(t, 40*time.Second)
	if watch.countRestarts() != 0 {
		t.Error("the watcher counted the sleep as a part of the problem")
	}
	watch.runFor(t, 40*time.Second)
	if watch.countRestarts() != 1 {
		t.Error("the watcher did not repair the problem after the sleep")
	}
}

func TestTheWatcherDoesNotRepeatWhatTheUserTookBack(t *testing.T) {
	undo := func(t *testing.T, watch *testWatch) {
		t.Helper()
		_, err := watch.Crew.Undo(t.Context(), "", func(repair.Record) {})
		if err != nil {
			t.Fatal(err)
		}
	}
	ends := map[string]func(t *testing.T, watch *testWatch, stopHelper func()){
		"in the settings of macOS": func(_ *testing.T, watch *testWatch, stopHelper func()) {
			watch.mac.Set(func(mac *fakemac.Mac) { mac.TypedNameServers = nil })
			stopHelper()
		},
		"while macOS is busy": func(t *testing.T, watch *testWatch, stopHelper func()) {
			t.Helper()
			watch.mac.Set(func(mac *fakemac.Mac) { mac.Refusal = errors.New("busy") })
			_, err := watch.Crew.Undo(t.Context(), "", func(repair.Record) {})
			if err == nil {
				t.Fatal("the undo succeeded at once")
			}
			watch.mac.Set(func(mac *fakemac.Mac) { mac.Refusal = nil })
			stopHelper()
		},
		"just before an update of the helper": func(t *testing.T, watch *testWatch, stopHelper func()) {
			t.Helper()
			undo(t, watch)
			watch.runFor(t, 5*time.Minute)
			stopHelper()
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			watch := newTestWatch(t, &fakemac.Mac{BrokenNameServer: true})
			watch.rules.DecideAlone(repair.ChangeNameServer, true)
			watch.Crew.Own.Permission = repair.PermissionOfAdministrator
			stopHelper := func() {}
			if strings.Contains(name, "helper") {
				socket := shortSocket(t)
				stopHelper = watch.startHelper(t, socket, t.TempDir())
				watch.Crew = repair.NewCrew(watch.Crew.Own, socket)
			}
			watch.runFor(t, 3*time.Minute)
			if len(watch.mac.TypedNameServers) == 0 {
				t.Fatal("the watcher did not change the server")
			}
			end(t, watch, stopHelper)
			watch.runFor(t, 10*time.Minute)
			if servers := watch.mac.TypedNameServers; len(servers) > 0 {
				t.Errorf("Deriba uses %q again, although the user took this back", servers)
			}
		})
	}
}

func TestTheWatcherObeysAnAnswerDuringItsChoice(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{IsStuck: true})
	watch.ReceivedBytes = func(context.Context, string, time.Duration) float64 {
		watch.rules.PausedUntilUnixSeconds = watch.now.Add(24 * time.Hour).Unix()
		return 0
	}
	watch.runFor(t, 3*time.Minute)
	if commands := watch.mac.ChangeCommands(); len(commands) > 0 {
		t.Errorf("Deriba ran %q, although the user had just forbidden it", commands)
	}
}

func TestAClockThatWasSetBackDoesNotStopTheWatcher(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{IsStuck: true})
	watch.runFor(t, 30*time.Second)
	watch.now = watch.now.Add(-3 * time.Hour)
	watch.runFor(t, 3*time.Minute)
	if watch.countRestarts() != 1 {
		t.Errorf("the watcher restarted the Wi-Fi %d times, want once", watch.countRestarts())
	}
}

func TestTheLogbookRemembersTheRepairsOfAnAbsentHelper(t *testing.T) {
	socket, records := shortSocket(t), t.TempDir()
	watch := newTestWatch(t, &fakemac.Mac{StuckNames: true})
	watch.Crew.Own.Permission = repair.PermissionOfAdministrator
	stop := watch.startHelper(t, socket, records)
	watch.Crew = repair.NewCrew(watch.Crew.Own, socket)
	watch.runFor(t, 3*time.Minute)
	stop()
	watch.runFor(t, 20*time.Second)
	stop = watch.startHelper(t, socket, records)
	watch.runFor(t, time.Minute)
	stop()
	if len(watch.events) != 1 {
		t.Errorf("got the events %q, want one", watch.events)
	}
	watch.now = watch.now.Add(40 * 24 * time.Hour)
	err := watch.Logbook.Update(&repair.Crew{Own: watch.Crew.Own}, watch.now)
	if err != nil || len(watch.Logbook.logged) != 0 {
		t.Errorf("the logbook still knows %v after 40 days (error %v)", watch.Logbook.logged, err)
	}
}

func TestTheLogbookSendsEachStateOnce(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{BrokenNameServer: true})
	record, err := watch.Crew.Perform(t.Context(), repair.ChangeNameServer, repair.OriginAsked, func(repair.Record) {})
	if err != nil {
		t.Fatal(err)
	}
	send := watch.Logbook.Send
	watch.Logbook.Send = func(string, map[string]any) error { return errors.New("the recorder is busy") }
	if watch.Logbook.Update(watch.Crew, watch.now) == nil {
		t.Error("the logbook hides that the recorder did not respond")
	}
	watch.Logbook.Send = send
	for range 2 {
		// A new watcher must read the file of the previous one.
		watch.Logbook = &Logbook{Path: watch.Logbook.Path, Send: send}
		err = watch.Logbook.Update(watch.Crew, watch.now)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(watch.events) != 1 {
		t.Fatalf("the events are %q, want one", watch.events)
	}
	watch.now = watch.now.Add(20 * time.Minute)
	_, err = watch.Crew.Undo(t.Context(), record.ID, func(repair.Record) {})
	if err != nil {
		t.Fatal(err)
	}
	err = watch.Logbook.Update(watch.Crew, watch.now)
	if err != nil {
		t.Fatal(err)
	}
	if len(watch.events) != 2 || !strings.Contains(watch.events[1], "You undid the repair.") {
		t.Errorf("the events are %q", watch.events)
	}
	watch.Logbook = &Logbook{Path: filepath.Join(t.TempDir(), "logged.json"), Send: send}
	err = watch.Logbook.Update(watch.Crew, watch.now.Add(2*time.Hour))
	if err != nil || len(watch.events) != 2 {
		t.Errorf("a repair of two hours ago is a new event: %q, %v", watch.events, err)
	}
}

// A disk can be full for a short time.
func TestTheLogbookWritesItsFileAfterAFailure(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{BrokenNameServer: true})
	_, err := watch.Crew.Perform(t.Context(), repair.ChangeNameServer, repair.OriginAsked, func(repair.Record) {})
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "missing")
	watch.Logbook.Path = filepath.Join(directory, "logged.json")
	if watch.Logbook.Update(watch.Crew, watch.now) == nil {
		t.Error("the logbook hides that it could not write its file")
	}
	err = os.Mkdir(directory, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = watch.Logbook.Update(watch.Crew, watch.now)
	if err != nil {
		t.Fatal(err)
	}
	watch.Logbook = &Logbook{Path: watch.Logbook.Path, Send: watch.Logbook.Send}
	err = watch.Logbook.Update(watch.Crew, watch.now)
	if err != nil || len(watch.events) != 1 {
		t.Errorf("after a restart, the events are %q and the error is %v, want one event", watch.events, err)
	}
}

func TestTheEventOfADetourDoesNotCoverItsWholeTime(t *testing.T) {
	record := repair.Record{ID: "a", Repair: repair.ChangeNameServer, State: repair.StateDone, StartedUnixSeconds: 100, EndedUnixSeconds: 104}
	if start := detailsOf(record)["started_at_unix_seconds"]; start != int64(100) {
		t.Errorf("the repair starts at %v", start)
	}
	record.State, record.EndedUnixSeconds = repair.StateUndone, 4000
	if start := detailsOf(record)["started_at_unix_seconds"]; start != int64(4000) {
		t.Errorf("the undo starts at %v", start)
	}
}

func TestTheComputersOfACompanyDoNotRestartAtOnce(t *testing.T) {
	watch := newTestWatch(t, &fakemac.Mac{})
	delays := map[time.Duration]bool{}
	for range 50 {
		delay := watch.RandomDelay()
		if delay < 0 || delay >= longestCompanyDelay {
			t.Fatalf("the delay is %v", delay)
		}
		delays[delay] = true
	}
	if len(delays) < 40 {
		t.Error("the delays are not random")
	}
}
