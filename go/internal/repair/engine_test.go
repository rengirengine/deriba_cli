package repair

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/system"
	"deriba/internal/system/fakemac"
)

// newTestEngine returns an engine for a simulated computer. Its clock advances only in calls of Pause.
func newTestEngine(t *testing.T, mac *fakemac.Mac) *Engine {
	t.Helper()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	return &Engine{
		Runner: mac, Checker: mac, Directory: filepath.Join(t.TempDir(), "repairs"), Permission: PermissionOfRoot,
		Now: func() time.Time { return now },
		Pause: func(ctx context.Context, duration time.Duration) error {
			now = now.Add(duration)
			return ctx.Err()
		},
	}
}

func ignore(Record) {}

// brokenMacs returns, for each repair, a simulated computer with the problem that it solves.
func brokenMacs() map[ID]*fakemac.Mac {
	return map[ID]*fakemac.Mac{
		OpenSignInPage:   {NeedsSignIn: true},
		TurnOnWiFi:       {WiFiIsOff: true},
		TurnOffProxy:     {Proxy: "127.0.0.1:8888"},
		RenewAddress:     {NeedsNewAddress: true},
		RestartWiFi:      {IsStuck: true, TypedAddress: true},
		DisconnectVPN:    {VPNIsConnected: true, VPNIsBroken: true},
		ClearNameCache:   {StuckNames: true},
		ChangeNameServer: {BrokenNameServer: true},
		TurnOffIPv6:      {BrokenIPv6: true},
	}
}

func TestEachRepairHelpsItsComputer(t *testing.T) {
	macs := brokenMacs()
	for _, repair := range Table {
		t.Run(string(repair.ID), func(t *testing.T) {
			mac := macs[repair.ID]
			if mac == nil {
				t.Fatal("there is no broken computer for this repair")
			}
			engine := newTestEngine(t, mac)
			fitting := Fitting(engine.Look(t.Context()), PermissionOfRoot)
			if len(fitting) == 0 || fitting[0].ID != repair.ID {
				t.Fatalf("got the repairs %v, want this one first", ids(fitting))
			}
			var states []State
			record, err := engine.Perform(t.Context(), repair.ID, OriginAsked, func(record Record) { states = append(states, record.State) })
			if err != nil || record.State != StateDone || !reflect.DeepEqual(states, []State{StateWorking, StateDone}) {
				t.Fatalf("got the record %+v, the states %v and the error %v", record, states, err)
			}
			if !repair.EndsAtOnce && !engine.Look(t.Context()).Reachability.Works() {
				t.Error("the connection does not work after the repair")
			}
			if again := Fitting(engine.Look(t.Context()), PermissionOfRoot); !repair.EndsAtOnce && len(again) > 0 {
				t.Errorf("the repairs %v still fit after the repair", ids(again))
			}
		})
	}
}

func ids(repairs []Repair) []ID {
	var names []ID
	for _, repair := range repairs {
		names = append(names, repair.ID)
	}
	return names
}

func TestWorkingComputerNeedsNothing(t *testing.T) {
	mac := &fakemac.Mac{}
	engine := newTestEngine(t, mac)
	if repairs := Fitting(engine.Look(t.Context()), PermissionOfRoot); len(repairs) > 0 {
		t.Errorf("the repairs %v fit to a computer that works", ids(repairs))
	}
	for _, repair := range Table {
		_, err := engine.Perform(t.Context(), repair.ID, OriginAsked, ignore)
		if !errors.Is(err, ErrNotNeeded) {
			t.Errorf("%s: got the error %v, want ErrNotNeeded", repair.ID, err)
		}
	}
	if changes := mac.ChangeCommands(); len(changes) > 0 {
		t.Errorf("the computer was changed: %q", changes)
	}
}

func TestRouterThatAnswersKeepsTheWiFi(t *testing.T) {
	engine := newTestEngine(t, &fakemac.Mac{ProviderIsDown: true})
	if repairs := Fitting(engine.Look(t.Context()), PermissionOfRoot); len(repairs) > 0 {
		t.Errorf("the repairs %v fit to a problem of the provider", ids(repairs))
	}
}

func TestACableWithoutARouterHidesNoProblem(t *testing.T) {
	for id, mac := range map[ID]*fakemac.Mac{
		RestartWiFi:      {IsStuck: true, HasStorageCable: true},
		TurnOnWiFi:       {WiFiIsOff: true, HasStorageCable: true},
		ChangeNameServer: {BrokenNameServer: true, HasStorageCable: true},
	} {
		engine := newTestEngine(t, mac)
		record, err := engine.Perform(t.Context(), id, OriginAsked, ignore)
		if err != nil || record.State != StateDone {
			t.Errorf("%s: got the record %+v and the error %v", id, record, err)
		}
	}
}

// settingsOf returns the settings that repairs can change.
func settingsOf(mac *fakemac.Mac) []any {
	return []any{mac.WiFiIsOff, slices.Clone(mac.TypedNameServers), mac.Proxy, mac.IPv6 == "Off", mac.VPNIsConnected}
}

// stubborn changes the computer so that the repair does not solve the problem.
func stubborn(id ID, mac *fakemac.Mac) *fakemac.Mac {
	mac.StaysStuck = true
	switch id {
	case RenewAddress:
		mac.IsStuck = true
	case TurnOffIPv6, ChangeNameServer, TurnOffProxy, DisconnectVPN:
		mac.StuckNames = true
	case ClearNameCache:
		mac.AfterChange = func(string) { mac.Set(func(mac *fakemac.Mac) { mac.StuckNames = true }) }
	}
	return mac
}

func TestUselessRepairIsTakenBack(t *testing.T) {
	for id, mac := range brokenMacs() {
		if id == OpenSignInPage || id == TurnOnWiFi {
			continue
		}
		t.Run(string(id), func(t *testing.T) {
			mac := stubborn(id, mac)
			before := settingsOf(mac)
			engine := newTestEngine(t, mac)
			record, err := engine.Perform(t.Context(), id, OriginAlone, ignore)
			if err != nil || record.State != StateNotDone || record.Reason != ReasonDidNotHelp {
				t.Fatalf("got the record %+v and the error %v", record, err)
			}
			if after := settingsOf(mac); !reflect.DeepEqual(before, after) {
				t.Errorf("the settings changed from %v to %v", before, after)
			}
			if record.Seconds() < 60 || record.Seconds() > 70 {
				t.Errorf("the repair took %d seconds, want about a minute", record.Seconds())
			}
		})
	}
}

func TestTheWiFiStaysOnForTheUser(t *testing.T) {
	tests := map[string]struct {
		mac *fakemac.Mac
		// wantSeconds is the time until the user can continue.
		wantSeconds int64
	}{
		"a hotel with a sign-in page":      {&fakemac.Mac{WiFiIsOff: true, NeedsSignIn: true}, 2},
		"a network that is not chosen yet": {&fakemac.Mac{WiFiIsOff: true, StuckNames: true}, 60},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			record, err := newTestEngine(t, test.mac).Perform(t.Context(), TurnOnWiFi, OriginAsked, ignore)
			if err != nil || record.State != StateDone || test.mac.WiFiIsOff || record.Seconds() != test.wantSeconds {
				t.Errorf("got the record %+v and the error %v, and the Wi-Fi is off: %v", record, err, test.mac.WiFiIsOff)
			}
		})
	}
	mac := &fakemac.Mac{WiFiIsOff: true, StuckNames: true}
	// Another program turns Wi-Fi off again.
	mac.AfterChange = func(string) { mac.Set(func(mac *fakemac.Mac) { mac.WiFiIsOff = true }) }
	record, err := newTestEngine(t, mac).Perform(t.Context(), TurnOnWiFi, OriginAsked, ignore)
	if err != nil || record.State != StateNotDone {
		t.Errorf("got the record %+v and the error %v for a Wi-Fi that stays off", record, err)
	}
}

// TestKilledRepair terminates the process after each of its commands. A panic simulates this, because it also
// skips all following commands.
func TestKilledRepair(t *testing.T) {
	for id := range brokenMacs() {
		for killedAfter := 1; killedAfter <= 2; killedAfter++ {
			mac := brokenMacs()[id]
			before := settingsOf(mac)
			engine := newTestEngine(t, mac)
			mac.AfterChange = func(string) {
				if len(mac.ChangeCommands()) == killedAfter {
					panic("killed")
				}
			}
			wasKilled := performUntilKilled(t, engine, id)
			mac.AfterChange = nil
			if !wasKilled || id == OpenSignInPage {
				continue
			}
			err := engine.Tend(t.Context(), ignore)
			if err != nil {
				t.Fatal(err)
			}
			want := StateUndone
			if id == TurnOnWiFi {
				// The user asked for this repair and may be using the connection since then.
				want = StateDone
				before = settingsOf(&fakemac.Mac{})
			}
			if after := settingsOf(mac); !reflect.DeepEqual(before, after) {
				t.Errorf("%s: the settings are %v after a kill at command %d, want %v", id, after, killedAfter, before)
			}
			records, err := engine.Records()
			if err != nil || len(records) != 1 || records[0].State != want || records[0].Reason != ReasonInterrupted {
				t.Errorf("%s: got the records %+v and the error %v", id, records, err)
			}
		}
	}
}

// The Mac lost power while the user entered the Wi-Fi password. The next Deriba command runs a day later.
func TestAnInterruptedRepairDoesNotCutTheConnectionLater(t *testing.T) {
	for _, test := range []struct {
		stuckNames bool
		reason     Reason
	}{{false, ReasonInterrupted}, {true, ReasonStays}} {
		mac := &fakemac.Mac{WiFiIsOff: true}
		engine := newTestEngine(t, mac)
		mac.AfterChange = func(string) { panic("killed") }
		performUntilKilled(t, engine, TurnOnWiFi)
		mac.AfterChange, mac.StuckNames = nil, test.stuckNames
		_ = engine.Pause(t.Context(), 24*time.Hour)
		err := engine.TakeBackInterrupted(t.Context(), ignore)
		records, _ := engine.Records()
		if err != nil || mac.WiFiIsOff || records[0].State != StateDone || records[0].Reason != test.reason {
			t.Errorf("the Wi-Fi is off: %v, the record is %+v, and the error is %v", mac.WiFiIsOff, records[0], err)
		}
		if records[0].Seconds() > 60 {
			t.Errorf("the repair took %d seconds, want only the time of its check", records[0].Seconds())
		}
	}
}

func performUntilKilled(t *testing.T, engine *Engine, id ID) (wasKilled bool) {
	t.Helper()
	defer func() { wasKilled = recover() != nil }()
	_, err := engine.Perform(t.Context(), id, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	return false
}

func TestInterruptedRepairIsTakenBack(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true, TypedNameServers: []string{fakemac.Router}}
	engine := newTestEngine(t, mac)
	ctx, cancel := context.WithCancel(t.Context())
	mac.AfterChange = func(string) { cancel() }
	record, err := engine.Perform(ctx, ChangeNameServer, OriginAsked, ignore)
	if err != nil || record.State != StateUndone || record.Reason != ReasonInterrupted {
		t.Fatalf("got the record %+v and the error %v", record, err)
	}
	if !reflect.DeepEqual(mac.TypedNameServers, []string{fakemac.Router}) {
		t.Errorf("got the name servers %q, want the old one", mac.TypedNameServers)
	}
}

func TestUndo(t *testing.T) {
	for _, repair := range Table {
		mac := brokenMacs()[repair.ID]
		before := settingsOf(mac)
		engine := newTestEngine(t, mac)
		_, err := engine.Perform(t.Context(), repair.ID, OriginAsked, ignore)
		if err != nil {
			t.Fatal(err)
		}
		record, err := engine.Undo(t.Context(), "", ignore)
		if !repair.HasUndo {
			if !errors.Is(err, ErrNothingToUndo) {
				t.Errorf("%s: got the error %v, want ErrNothingToUndo", repair.ID, err)
			}
			continue
		}
		if err != nil || record.State != StateUndone || record.Reason != ReasonAsked {
			t.Errorf("%s: got the record %+v and the error %v", repair.ID, record, err)
		}
		if after := settingsOf(mac); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: the settings are %v after the undo, want %v", repair.ID, after, before)
		}
	}
}

func TestUndoIgnoresOldRepairs(t *testing.T) {
	mac := &fakemac.Mac{WiFiIsOff: true}
	engine := newTestEngine(t, mac)
	crew := &Crew{Own: engine}
	perform := func(id ID) Record {
		_ = engine.Pause(t.Context(), 21*24*time.Hour)
		record, err := engine.Perform(t.Context(), id, OriginAsked, ignore)
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	turnedOn := perform(TurnOnWiFi)
	mac.IsStuck = true
	perform(RestartWiFi)
	for name, undo := range map[string]func(context.Context, string, func(Record)) (Record, error){"engine": engine.Undo, "crew": crew.Undo} {
		record, err := undo(t.Context(), "", ignore)
		if !errors.Is(err, ErrNothingToUndo) || mac.WiFiIsOff {
			t.Errorf("%s: the undo took back %+v of three weeks ago (error %v)", name, record, err)
		}
	}
	record, err := crew.Undo(t.Context(), turnedOn.ID, ignore)
	if err != nil || !mac.WiFiIsOff {
		t.Errorf("got the record %+v and the error %v for a repair that the user named", record, err)
	}

	// A temporary repair remains in effect after a newer repair.
	mac.Set(func(mac *fakemac.Mac) { mac.WiFiIsOff, mac.BrokenNameServer = false, true })
	perform(ChangeNameServer)
	mac.IsStuck = true
	perform(RestartWiFi)
	record, err = crew.Undo(t.Context(), "", ignore)
	if err != nil || record.Repair != ChangeNameServer || len(mac.TypedNameServers) > 0 {
		t.Errorf("got the record %+v and the error %v, want the detour", record, err)
	}
}

func TestDetourEndsWhenTheOldWayWorks(t *testing.T) {
	recovers := map[ID]func(mac *fakemac.Mac){
		ChangeNameServer: func(mac *fakemac.Mac) { mac.BrokenNameServer = false },
		TurnOffProxy:     func(mac *fakemac.Mac) { mac.ProxyWorks = true },
		TurnOffIPv6:      func(mac *fakemac.Mac) { mac.BrokenIPv6 = false },
	}
	for _, repair := range Table {
		if !repair.IsTemporary {
			continue
		}
		mac := brokenMacs()[repair.ID]
		before := settingsOf(mac)
		engine := newTestEngine(t, mac)
		_, err := engine.Perform(t.Context(), repair.ID, OriginAsked, ignore)
		if err != nil {
			t.Fatal(err)
		}
		during := settingsOf(mac)
		_ = engine.Pause(t.Context(), 61*time.Minute)
		err = engine.Tend(t.Context(), ignore)
		if err != nil || !reflect.DeepEqual(settingsOf(mac), during) {
			t.Errorf("%s: the detour ended although the old way still fails (error %v)", repair.ID, err)
		}
		mac.Set(recovers[repair.ID])
		_ = engine.Pause(t.Context(), 61*time.Minute)
		var last Record
		err = engine.Tend(t.Context(), func(record Record) { last = record })
		if err != nil || last.State != StateUndone || last.Reason != ReasonOldWayWorks {
			t.Errorf("%s: got the record %+v and the error %v", repair.ID, last, err)
		}
		if after := settingsOf(mac); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: the settings are %v after the detour, want %v", repair.ID, after, before)
		}
	}
}

// byHand undoes each temporary repair as a user does in System Settings.
var byHand = map[ID]func(mac *fakemac.Mac){
	ChangeNameServer: func(mac *fakemac.Mac) { mac.TypedNameServers = nil },
	TurnOffProxy:     func(mac *fakemac.Mac) { mac.Proxy = "127.0.0.1:8888" },
	TurnOffIPv6:      func(mac *fakemac.Mac) { mac.IPv6 = "Automatic" },
}

func TestADetourEndsByHand(t *testing.T) {
	for _, repair := range Table {
		if !repair.IsTemporary {
			continue
		}
		mac := brokenMacs()[repair.ID]
		before := settingsOf(mac)
		engine := newTestEngine(t, mac)
		_, err := engine.Perform(t.Context(), repair.ID, OriginAlone, ignore)
		if err != nil {
			t.Fatal(err)
		}
		mac.Set(byHand[repair.ID])
		err = engine.Tend(t.Context(), ignore)
		records, _ := engine.Records()
		if err != nil || records[0].State != StateUndone || records[0].Reason != ReasonAsked {
			t.Errorf("%s: got the record %+v and the error %v, want an undo of the user", repair.ID, records[0], err)
		}
		if after := settingsOf(mac); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: the settings are %v, want %v", repair.ID, after, before)
		}
	}
}

func TestUndoKeepsLaterSettings(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true}
	engine := newTestEngine(t, mac)
	_, err := engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Set(func(mac *fakemac.Mac) { mac.TypedNameServers = []string{"9.9.9.9"} })
	_, err = engine.Undo(t.Context(), "", ignore)
	if err != nil || !reflect.DeepEqual(mac.TypedNameServers, []string{"9.9.9.9"}) {
		t.Errorf("got the name servers %q and the error %v, want the ones that the user typed later", mac.TypedNameServers, err)
	}
}

// Deriba used the servers of Cloudflare and Google until December 2026.
func TestTheUpdateEndsTheDetourOfAnEarlierVersion(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true}
	engine := newTestEngine(t, mac)
	_, err := engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Set(func(mac *fakemac.Mac) {
		mac.TypedNameServers, mac.BrokenNameServer = []string{"1.1.1.1", "8.8.8.8"}, false
	})
	err = engine.Tend(t.Context(), ignore)
	if err != nil || len(mac.TypedNameServers) > 0 {
		t.Errorf("got the name servers %q and the error %v, want the ones of the network", mac.TypedNameServers, err)
	}
}

func TestATypedIPv6AddressStays(t *testing.T) {
	ends := map[string]func(engine *Engine) error{
		"the hourly attempt": func(engine *Engine) error {
			_ = engine.Pause(t.Context(), 61*time.Minute)
			return engine.Tend(t.Context(), ignore)
		},
		"an undo": func(engine *Engine) error {
			_, err := engine.Undo(t.Context(), "", ignore)
			return err
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			mac := &fakemac.Mac{BrokenIPv6: true}
			engine := newTestEngine(t, mac)
			_, err := engine.Perform(t.Context(), TurnOffIPv6, OriginAsked, ignore)
			if err != nil {
				t.Fatal(err)
			}
			mac.Set(func(mac *fakemac.Mac) { mac.IPv6 = "Manual" })
			err = end(engine)
			records, _ := engine.Records()
			if err != nil || mac.IPv6 != "Manual" || records[0].State != StateUndone || records[0].Reason != ReasonAsked {
				t.Errorf("IPv6 is %q, the record is %+v, and the error is %v", mac.IPv6, records[0], err)
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	tests := map[string]struct {
		mac        *fakemac.Mac
		repair     ID
		permission Permission
		want       error
	}{
		"a proxy of the company":  {&fakemac.Mac{Proxy: "x", ProxyIsOfCompany: true}, TurnOffProxy, PermissionOfRoot, ErrOfCompany},
		"a name of nothing":       {&fakemac.Mac{}, "rm -rf /", PermissionOfRoot, ErrUnknown},
		"a repair for root":       {&fakemac.Mac{StuckNames: true}, ClearNameCache, PermissionOfAdministrator, ErrPermission},
		"a repair for an admin":   {&fakemac.Mac{IsStuck: true}, RestartWiFi, PermissionOfEveryone, ErrPermission},
		"an address by hand":      {&fakemac.Mac{NeedsNewAddress: true, TypedAddress: true}, RenewAddress, PermissionOfRoot, ErrNotNeeded},
		"name servers of the VPN": {&fakemac.Mac{VPNIsConnected: true, BrokenNameServer: true}, ChangeNameServer, PermissionOfRoot, ErrNotNeeded},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			engine := newTestEngine(t, test.mac)
			engine.Permission = test.permission
			_, err := engine.Perform(t.Context(), test.repair, OriginAsked, ignore)
			if !errors.Is(err, test.want) {
				t.Errorf("got the error %v, want %v", err, test.want)
			}
			if changes := test.mac.ChangeCommands(); len(changes) > 0 {
				t.Errorf("the computer was changed: %q", changes)
			}
		})
	}
}

func TestRefusedCommand(t *testing.T) {
	mac := &fakemac.Mac{IsStuck: true, Refusal: errors.New("Command requires admin privileges.")}
	engine := newTestEngine(t, mac)
	record, err := engine.Perform(t.Context(), RestartWiFi, OriginAsked, ignore)
	if err != nil || record.State != StateNotDone || record.Reason != ReasonFailed || record.Problem != mac.Refusal.Error() {
		t.Fatalf("got the record %+v and the error %v", record, err)
	}
}

func TestUndoIsTriedAgain(t *testing.T) {
	mac := &fakemac.Mac{IsStuck: true}
	engine := newTestEngine(t, mac)
	mac.AfterChange = func(string) {
		mac.Set(func(mac *fakemac.Mac) { mac.Refusal = errors.New("the settings are locked") })
	}
	record, err := engine.Perform(t.Context(), RestartWiFi, OriginAsked, ignore)
	if err == nil || record.State != StateWorking || !mac.WiFiIsOff {
		t.Fatalf("got the record %+v and the error %v, want one that waits for its undo", record, err)
	}
	mac.AfterChange, mac.Refusal = nil, nil
	err = engine.Tend(t.Context(), ignore)
	records, _ := engine.Records()
	if err != nil || records[0].State != StateNotDone || records[0].Reason != ReasonFailed || mac.WiFiIsOff {
		t.Errorf("got the records %+v and the error %v", records, err)
	}

	mac = &fakemac.Mac{BrokenNameServer: true}
	engine = newTestEngine(t, mac)
	_, err = engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Refusal = errors.New("the settings are locked")
	_, err = engine.Undo(t.Context(), "", ignore)
	mac.Refusal = nil
	if err == nil || engine.Tend(t.Context(), ignore) != nil {
		t.Fatalf("got the error %v, want the one of macOS and then none", err)
	}
	records, _ = engine.Records()
	if records[0].State != StateUndone || records[0].Reason != ReasonAsked {
		t.Errorf("got the record %+v, want one that knows who asked for the undo", records[0])
	}
}

func TestOneRefusedUndoIsReportedOnce(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true}
	engine := newTestEngine(t, mac)
	for range 3 {
		_, err := engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
		if err != nil {
			t.Fatal(err)
		}
		_, err = engine.Undo(t.Context(), "", ignore)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Refusal = errors.New("the settings are locked")
	_, _ = engine.Undo(t.Context(), "", ignore)
	err = engine.Tend(t.Context(), ignore)
	if err == nil || strings.Count(err.Error(), "the settings are locked") != 1 {
		t.Errorf("got the error %v, want one line", err)
	}
}

// The dashboard offers the undo again after macOS refused it, so ErrNothingToUndo would be wrong.
func TestASecondUndoTriesItAgain(t *testing.T) {
	for _, failures := range []int{1, mostFailedUndos} {
		mac := &fakemac.Mac{BrokenNameServer: true}
		engine := newTestEngine(t, mac)
		record, err := engine.Perform(t.Context(), ChangeNameServer, OriginCompany, ignore)
		if err != nil {
			t.Fatal(err)
		}
		mac.Refusal = errors.New("the settings are locked")
		for range failures {
			_, err = engine.Undo(t.Context(), record.ID, ignore)
			if err == nil || errors.Is(err, ErrNothingToUndo) {
				t.Fatalf("got the error %v, want the one of macOS", err)
			}
		}
		mac.Refusal = nil
		record, err = engine.Undo(t.Context(), record.ID, ignore)
		if err != nil || record.State != StateUndone || record.Reason != ReasonAsked || len(mac.TypedNameServers) != 0 {
			t.Errorf("after %d failures: got the record %+v and the error %v", failures, record, err)
		}
		_, err = engine.Undo(t.Context(), record.ID, ignore)
		if !errors.Is(err, ErrNothingToUndo) {
			t.Errorf("after the undo: got the error %v", err)
		}
	}
}

// The VPN of a company can get a new identifier, and a user can rename a network service.
func TestAnImpossibleUndoEnds(t *testing.T) {
	refusal := errors.New("scutil: No service")
	ends := map[string]func(t *testing.T, engine *Engine){
		"the user asks for the undo": func(t *testing.T, engine *Engine) {
			record, err := engine.Undo(t.Context(), "", ignore)
			if err == nil || record.State != StateWorking {
				t.Errorf("got the record %+v and the error %v, want one that waits for its undo", record, err)
			}
		},
		"the process is gone": func(t *testing.T, engine *Engine) {
			records, _ := engine.Records()
			records[0].State = StateWorking
			err := engine.store().write(records[0])
			if err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			mac := &fakemac.Mac{VPNIsConnected: true, VPNIsBroken: true}
			engine := newTestEngine(t, mac)
			_, err := engine.Perform(t.Context(), DisconnectVPN, OriginAsked, ignore)
			if err != nil {
				t.Fatal(err)
			}
			mac.Set(func(mac *fakemac.Mac) { mac.Refusal = refusal })
			end(t, engine)
			// The user has lost the permission in the meantime. The attempts must still end.
			engine.Permission = PermissionOfNobody
			for range mostFailedUndos {
				_ = engine.Tend(t.Context(), ignore)
			}
			records, _ := engine.Records()
			if records[0].State != StateUndone || records[0].Reason != ReasonNotRestored || records[0].Problem != refusal.Error() {
				t.Errorf("got the record %+v, want one that says that the VPN is not back", records[0])
			}
			if err = engine.Tend(t.Context(), ignore); err != nil {
				t.Errorf("Deriba still tries it: %v", err)
			}
		})
	}
}

func TestEachUndoCanFailHonestly(t *testing.T) {
	for _, repair := range Table {
		record := Record{Repair: repair.ID, State: StateUndone, Reason: ReasonNotRestored}
		if (record.LeftToDo() == "") != (repair.undo == nil) {
			t.Errorf("%s: got %q for a person whose old setting is not back", repair.ID, record.LeftToDo())
		}
		record.Reason = ReasonAsked
		if record.LeftToDo() != "" {
			t.Errorf("%s: got %q after an undo that succeeded", repair.ID, record.LeftToDo())
		}
	}
}

func TestADetourOfARenamedServiceEnds(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true}
	engine := newTestEngine(t, mac)
	record, err := engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	record.Saved.Service = "My Wi-Fi"
	err = engine.store().write(record)
	if err != nil {
		t.Fatal(err)
	}
	for range mostFailedUndos {
		_ = engine.Tend(t.Context(), ignore)
	}
	records, _ := engine.Records()
	if hasOpenRepairs, _ := engine.HasOpenRepairs(); hasOpenRepairs || records[0].Reason != ReasonNotRestored {
		t.Errorf("got the record %+v, want one that says that the old servers are not back", records[0])
	}
}

func TestTheLastStepWaitsForTheUndo(t *testing.T) {
	mac := &fakemac.Mac{BrokenNameServer: true}
	engine := newTestEngine(t, mac)
	_, err := engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Set(func(mac *fakemac.Mac) { mac.Refusal = errors.New("the settings are locked") })
	mac.AfterChange = func(string) {
		if len(mac.ChangeCommands()) == 3 {
			mac.Set(func(mac *fakemac.Mac) { mac.Refusal = nil })
		}
	}
	err = engine.TakeBackAll(t.Context(), ignore)
	if err != nil || len(mac.TypedNameServers) > 0 {
		t.Errorf("the servers are %v after the undo, and the error is %v", mac.TypedNameServers, err)
	}

	mac = &fakemac.Mac{BrokenNameServer: true}
	engine = newTestEngine(t, mac)
	_, err = engine.Perform(t.Context(), ChangeNameServer, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Set(func(mac *fakemac.Mac) { mac.Refusal = errors.New("the settings are locked") })
	if err = engine.TakeBackAll(t.Context(), ignore); err == nil {
		t.Error("nobody hears that the old servers are not back")
	}
	if err = engine.TakeBackAll(t.Context(), ignore); err != nil {
		t.Errorf("the helper can never go away: %v", err)
	}
}

func TestOnlyOneRepairAtATime(t *testing.T) {
	engine := newTestEngine(t, &fakemac.Mac{IsStuck: true})
	release, err := engine.store().lock()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = engine.Perform(t.Context(), RestartWiFi, OriginAsked, ignore)
	if !errors.Is(err, ErrBusy) {
		t.Errorf("got the error %v, want ErrBusy", err)
	}
	if err := engine.Tend(t.Context(), ignore); err != nil {
		t.Errorf("got the error %v, want none while a repair is running", err)
	}
}

func TestDamagedRecordsAreSkipped(t *testing.T) {
	engine := newTestEngine(t, &fakemac.Mac{IsStuck: true})
	_, err := engine.Perform(t.Context(), RestartWiFi, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261227T090000-restart_wifi.json", "other.json"} {
		err = os.WriteFile(filepath.Join(engine.Directory, name), []byte("{"), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
	// This record comes from a newer version of Deriba.
	unknown := Record{ID: "20261227T110000-new_repair", Repair: "new_repair", State: StateWorking}
	err = engine.store().write(unknown)
	if err != nil {
		t.Fatal(err)
	}
	records, err := engine.Records()
	if err != nil || len(records) != 1 {
		t.Errorf("got %d records and the error %v, want one", len(records), err)
	}
}

func TestTableIsComplete(t *testing.T) {
	for _, repair := range Table {
		if repair.fits == nil || repair.save == nil || repair.change == nil || repair.helped == nil && !repair.EndsAtOnce {
			t.Errorf("%s: a function is missing", repair.ID)
		}
		if (repair.HasUndo || repair.IsTemporary) && repair.undo == nil {
			t.Errorf("%s: the undo is missing", repair.ID)
		}
		if repair.IsHarmless && !repair.MayRunAlone {
			t.Errorf("%s: a harmless repair may run alone", repair.ID)
		}
	}
	if !slices.Equal(system.PublicNameServers, []string{"1.1.1.1", "9.9.9.9"}) {
		t.Error("the name servers of the detour changed: update the wiki, the card and the privacy page")
	}
}

func TestTheIPv6DetourEndsInANetworkWithoutIPv4(t *testing.T) {
	mac := &fakemac.Mac{BrokenIPv6: true}
	engine := newTestEngine(t, mac)
	_, err := engine.Perform(t.Context(), TurnOffIPv6, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	// The computer has only a self-assigned address, because the network does not support IPv4.
	mac.Set(func(mac *fakemac.Mac) { mac.NeedsNewAddress = true })
	err = engine.Tend(t.Context(), ignore)
	if err != nil || mac.IPv6 != "Off" {
		t.Fatalf("a short break of the router ended the detour (error %v)", err)
	}
	_ = engine.Pause(t.Context(), 61*time.Minute)
	err = engine.Tend(t.Context(), ignore)
	records, _ := engine.Records()
	if err != nil || mac.IPv6 != "Automatic" || records[0].Reason != ReasonOtherNetwork {
		t.Errorf("IPv6 is %q, the record is %+v, and the error is %v", mac.IPv6, records[0], err)
	}
}

// The recorder can stop while it tests the previous settings, and macOS can refuse to apply the repair again.
func TestAnInterruptedTestOfTheOldWayIsNotAnUndoOfTheUser(t *testing.T) {
	refusal := errors.New("the settings are locked")
	for name, interrupt := range map[string]func(mac *fakemac.Mac, stop func()){
		"the recorder stops": func(_ *fakemac.Mac, stop func()) { stop() },
		"macOS refuses":      func(mac *fakemac.Mac, _ func()) { mac.Set(func(mac *fakemac.Mac) { mac.Refusal = refusal }) },
	} {
		t.Run(name, func(t *testing.T) {
			mac := &fakemac.Mac{BrokenIPv6: true}
			engine := newTestEngine(t, mac)
			_, err := engine.Perform(t.Context(), TurnOffIPv6, OriginAlone, ignore)
			if err != nil {
				t.Fatal(err)
			}
			_ = engine.Pause(t.Context(), 61*time.Minute)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			engine.Runner = runnerUntilCanceled{mac}
			// The connection is checked for the second time after the undo.
			engine.Checker = checkerWithHook{Mac: mac, beforeCheck: func() {
				if mac.IPv6 != "Off" {
					interrupt(mac, stop)
				}
			}}
			err = engine.Tend(ctx, ignore)
			if (err != nil) != (name == "macOS refuses") {
				t.Errorf("got the error %v", err)
			}
			mac.Set(func(mac *fakemac.Mac) { mac.Refusal = nil })
			engine.Checker = mac
			err = engine.Tend(t.Context(), ignore)
			records, _ := engine.Records()
			if err != nil || mac.IPv6 != "Automatic" || records[0].State != StateUndone || records[0].Reason != ReasonInterrupted {
				t.Errorf("IPv6 is %q, the record is %+v, and the error is %v", mac.IPv6, records[0], err)
			}
		})
	}
}

func TestTheIPv6DetourStaysDuringAnOutage(t *testing.T) {
	mac := &fakemac.Mac{BrokenIPv6: true}
	engine := newTestEngine(t, mac)
	_, err := engine.Perform(t.Context(), TurnOffIPv6, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Set(func(mac *fakemac.Mac) { mac.ProviderIsDown = true })
	_ = engine.Pause(t.Context(), 61*time.Minute)
	err = engine.Tend(t.Context(), ignore)
	records, _ := engine.Records()
	if err != nil || mac.IPv6 != "Off" || records[0].State != StateDone {
		t.Errorf("IPv6 is %q, the record is %+v, and the error is %v", mac.IPv6, records[0], err)
	}
}

func TestAProxyThatTheUserLeftOffStaysOff(t *testing.T) {
	mac := &fakemac.Mac{Proxy: "127.0.0.1:8888"}
	engine := newTestEngine(t, mac)
	_, err := engine.Perform(t.Context(), TurnOffProxy, OriginAsked, ignore)
	if err != nil {
		t.Fatal(err)
	}
	mac.Set(byHand[TurnOffProxy])
	changes := len(mac.ChangeCommands())
	err = engine.Tend(t.Context(), ignore)
	if err != nil || len(mac.ChangeCommands()) != changes {
		t.Errorf("Deriba changed the settings of the user: %q (error %v)", mac.ChangeCommands()[changes:], err)
	}
}

// runnerUntilCanceled refuses all commands after the cancellation, like system.Commands.
type runnerUntilCanceled struct{ mac *fakemac.Mac }

func (runner runnerUntilCanceled) Run(ctx context.Context, program string, arguments ...string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return runner.mac.Run(ctx, program, arguments...)
}

// checkerWithHook calls beforeCheck before each check of the connection.
type checkerWithHook struct {
	*fakemac.Mac
	beforeCheck func()
}

func (checker checkerWithHook) Check(ctx context.Context, settings system.Settings) system.Reachability {
	checker.beforeCheck()
	return checker.Mac.Check(ctx, settings)
}
