package monitor

// Most tests in this file run in synctest bubbles, where waiting takes no real time. Their samplings do not
// use the network.

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/recorder"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

// testComputer simulates a computer whose targets respond to every ping.
type testComputer struct {
	// mutex protects the fields below, which the goroutines of the monitor also access.
	mutex   sync.Mutex
	plans   []probe.SamplingPlan
	savings []bool
	// The link receives bytesPerSecond, beginning at startedAt.
	startedAt      time.Time
	bytesPerSecond uint64
	reading        link.Reading
	readingError   error
}

var errInvalidPlan = errors.New("a target does not have a host")

func newTestComputer() *testComputer {
	isWiFi := true
	isSavingEnergy := false
	return &testComputer{
		startedAt:      time.Now(),
		bytesPerSecond: 1000,
		reading:        link.Reading{IsWiFiInterface: &isWiFi, WiFi: &link.WiFi{SignalDBm: -55}, IsSavingEnergy: &isSavingEnergy},
	}
}

func (computer *testComputer) system() system {
	return system{
		newSampling:  computer.newSampling,
		readCounters: computer.readCounters,
		readComputer: func(context.Context, string) (link.Reading, error) {
			computer.mutex.Lock()
			defer computer.mutex.Unlock()
			return computer.reading, computer.readingError
		},
	}
}

// change modifies the computer while a monitor is running.
func (computer *testComputer) change(change func()) {
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	change()
}

func (computer *testComputer) startedPlans() []probe.SamplingPlan {
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	return slices.Clone(computer.plans)
}

func (computer *testComputer) callsOfSetSaving() []bool {
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	return slices.Clone(computer.savings)
}

func (computer *testComputer) readCounters(string) (link.Counters, error) {
	computer.mutex.Lock()
	defer computer.mutex.Unlock()
	seconds := uint64(time.Since(computer.startedAt).Seconds())
	return link.Counters{ReceivedBytes: seconds * computer.bytesPerSecond, ReceivedPackets: seconds}, nil
}

func (computer *testComputer) newSampling(plan probe.SamplingPlan) (sampling, error) {
	for _, target := range plan.Probes[0].Targets {
		if target.Host == "" {
			return nil, errInvalidPlan
		}
	}
	return &testSampling{computer: computer, plan: plan}, nil
}

// testSampling simulates one ping per second to each target.
type testSampling struct {
	computer *testComputer
	plan     probe.SamplingPlan
}

var testNetwork = probe.NetworkDescription{IPv4: probe.IPVersionDescription{
	ReachesInternet: true,
	InterfaceName:   "test0",
	Gateway:         net.IPAddr{IP: net.IPv4(192, 0, 2, 1)},
}}

func (sampling *testSampling) Run(ctx context.Context, receive func(probe.SamplingReport)) {
	sampling.computer.change(func() { sampling.computer.plans = append(sampling.computer.plans, sampling.plan) })
	now := time.Now()
	receive(probe.SamplingReport{
		Observations:  []sampler.Observation{sampler.NetworkChange{At: now, Network: sampler.Network{IPv4: "test0"}}},
		Network:       &testNetwork,
		CompleteUntil: now,
	})
	for ctx.Err() == nil {
		report := probe.SamplingReport{CompleteUntil: time.Now()}
		for _, target := range sampling.plan.Probes[0].Targets {
			report.Observations = append(report.Observations, sampler.Ping{
				TargetIdentifier: target.Identifier,
				SentAt:           time.Now(),
				Interval:         time.Second,
				Outcome:          sampler.OutcomeAnswered,
				RoundTripTime:    20 * time.Millisecond,
				Address:          "192.0.2.7",
			})
		}
		receive(report)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func (sampling *testSampling) SetSaving(isSaving bool) {
	sampling.computer.change(func() { sampling.computer.savings = append(sampling.computer.savings, isSaving) })
}

func (sampling *testSampling) KnownAddresses() map[string]string {
	return map[string]string{"Office": "192.0.2.7", "Site": "192.0.2.8"}
}

// planOf returns a plan for targets in the form "identifier host".
func planOf(targets ...string) Plan {
	plan := Plan{sampling: probe.SamplingPlan{Probes: []probe.SampledProbe{{ProbeType: "ICMP"}}}}
	for _, target := range targets {
		identifier, host, _ := strings.Cut(target, " ")
		sampledProbe := &plan.sampling.Probes[0]
		sampledProbe.Targets = append(sampledProbe.Targets, probe.SampledTarget{
			Target: probe.Target{Identifier: identifier, Host: host},
			Pace:   sampler.FixedPace(time.Second),
		})
		plan.Targets = append(plan.Targets, pinglog.TargetDocument{
			TargetIdentifier: identifier,
			Host:             host,
			ProbeType:        "ICMP",
			IntervalSeconds:  1,
		})
	}
	return plan
}

// startMonitor returns a monitor that is closed at the end of the test.
func startMonitor(t *testing.T, directory string, computer *testComputer) *Monitor {
	t.Helper()
	opened, err := recorder.Open(recorder.Options{DataDirectory: directory, RetroVersion: "1.0.0", Sync: safefile.Skip}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	monitor := start(opened, computer.system())
	t.Cleanup(func() { closeMonitor(t, monitor) })
	return monitor
}

func closeMonitor(t *testing.T, monitor *Monitor) {
	t.Helper()
	err := monitor.Close()
	if err != nil {
		t.Error(err)
	}
}

func switchTo(t *testing.T, monitor *Monitor, plan Plan) {
	t.Helper()
	err := monitor.Switch(plan)
	if err != nil {
		t.Fatal(err)
	}
}

// recordsOfPlan returns the records since the start of the current plan.
func recordsOfPlan(t *testing.T, monitor *Monitor) []pinglog.Record {
	t.Helper()
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	answer, err := monitor.Next(ended, nil)
	if err != nil {
		t.Fatal(err)
	}
	var records []pinglog.Record
	for _, line := range answer.Records {
		record, err := pinglog.DecodeRecord(line.Text)
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	return records
}

func recordsOf[Type pinglog.Record](records []pinglog.Record) []Type {
	var found []Type
	for _, record := range records {
		if typed, isType := record.(Type); isType {
			found = append(found, typed)
		}
	}
	return found
}

func TestAMonitorRecordsEachMinuteWithItsLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newTestComputer()
		monitor := startMonitor(t, t.TempDir(), computer)
		switchTo(t, monitor, planOf("Office office.example.com", "Site www.example.com"))
		time.Sleep(125 * time.Second)
		records := recordsOfPlan(t, monitor)

		networks := recordsOf[*pinglog.NetworkRecord](records)
		if len(networks) != 1 {
			t.Fatalf("%d records of the network, want 1", len(networks))
		}
		network := networks[0].Network
		if !network.IsConnected || *network.InterfaceName != "test0" || !*network.IsWiFi || !slices.Equal(network.GatewayAddresses, []string{"192.0.2.1"}) {
			t.Errorf("the network is %+v", network)
		}
		minutes := recordsOf[*pinglog.MinuteRecord](records)
		if len(minutes) != 2 {
			t.Fatalf("%d minutes, want 2", len(minutes))
		}
		for _, minute := range minutes {
			if len(minute.Targets) != 2 || minute.Targets[0].Sent != 60 || minute.Targets[0].Lost != 0 {
				t.Errorf("the targets of the minute are %+v", minute.Targets)
			}
			if minute.Link == nil || jsonvalue.ZeroWhenNull(minute.Link.InterfaceName) != "test0" || *minute.Link.WiFi.SignalDBm != -55 {
				t.Fatalf("the link of the minute is %+v", minute.Link)
			}
			// The counters of testComputer increase once per second, so the rate is not exact.
			receivedBitsPerSecond := *minute.Link.ReceivedBitsPerSecond
			if receivedBitsPerSecond < 7800 || receivedBitsPerSecond > 8200 {
				t.Errorf("the link received %v bits per second, want about 8000", receivedBitsPerSecond)
			}
		}
	})
}

func TestAMonitorContinuesWithAnotherPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newTestComputer()
		monitor := startMonitor(t, t.TempDir(), computer)
		switchTo(t, monitor, planOf("Office office.example.com", "Site www.example.com"))
		time.Sleep(70 * time.Second)
		firstRecords := recordsOfPlan(t, monitor)
		switchTo(t, monitor, planOf("Office office.example.com", "Site www.example.com"))
		time.Sleep(5 * time.Second)
		if len(computer.startedPlans()) != 1 {
			t.Errorf("an equal plan started another sampling")
		}

		err := monitor.Switch(planOf("Office"))
		if !errors.Is(err, errInvalidPlan) || len(computer.startedPlans()) != 1 {
			t.Errorf("a plan that is not valid: error %v and %d samplings", err, len(computer.startedPlans()))
		}

		switchTo(t, monitor, planOf("Office office.example.com", "Site other.example.com"))
		time.Sleep(60 * time.Second)
		plans := computer.startedPlans()
		if len(plans) != 2 {
			t.Fatalf("%d samplings, want 2", len(plans))
		}
		targets := plans[1].Probes[0].Targets
		if targets[0].KnownAddress != "192.0.2.7" || targets[1].KnownAddress != "" {
			t.Errorf("the known addresses are %q and %q, want only the one of the unchanged target", targets[0].KnownAddress, targets[1].KnownAddress)
		}
		records := recordsOfPlan(t, monitor)
		targetRecords := recordsOf[*pinglog.TargetsRecord](records)
		if len(targetRecords) != 1 || targetRecords[0].Targets[1].Host != "other.example.com" {
			t.Errorf("the records since the present plan start with %+v", targetRecords)
		}
		minutes := recordsOf[*pinglog.MinuteRecord](slices.Concat(firstRecords, records))
		if len(minutes) != 2 || minutes[1].Targets[0].Sent < 60 {
			t.Errorf("the second one of %d minutes has %d pings to the unchanged target, want at least 60", len(minutes), minutes[1].Targets[0].Sent)
		}
		if pauses := recordsOf[*pinglog.PauseRecord](records); len(pauses) > 0 {
			t.Errorf("the change of the plan is the pause %+v", pauses[0])
		}
	})
}

func TestAMonitorPingsLessOftenOnBattery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newTestComputer()
		monitor := startMonitor(t, t.TempDir(), computer)
		switchTo(t, monitor, planOf("Office office.example.com"))
		time.Sleep(10 * time.Second)
		isSavingEnergy := true
		computer.change(func() { computer.reading.IsSavingEnergy = &isSavingEnergy })
		time.Sleep(time.Minute)
		if savings := computer.callsOfSetSaving(); !slices.Equal(savings, []bool{true}) {
			t.Fatalf("the calls of SetSaving are %v, want one", savings)
		}

		// After a failed reading, the energy-saving state must remain unchanged.
		computer.change(func() {
			computer.reading = link.Reading{}
			computer.readingError = errors.New("the helper program failed")
		})
		time.Sleep(time.Minute)
		switchTo(t, monitor, planOf("Site www.example.com"))
		time.Sleep(time.Second)
		savings := computer.callsOfSetSaving()
		isNextSamplingSaving := computer.startedPlans()[1].IsSaving
		if len(savings) != 1 || !isNextSamplingSaving {
			t.Errorf("the calls of SetSaving are %v, and the next sampling saves energy: %v", savings, isNextSamplingSaving)
		}
	})
}

func TestAMonitorReportsItsProblem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		directory := t.TempDir()
		monitor := startMonitor(t, directory, newTestComputer())
		// The recorder cannot create its history directory, because a file with this name exists.
		obstacle := filepath.Join(directory, "history")
		err := os.WriteFile(obstacle, nil, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		switchTo(t, monitor, planOf("Office office.example.com"))
		time.Sleep(70 * time.Second)
		problem := monitor.Problem()
		if !strings.Contains(problem, obstacle) || strings.Contains(problem, "\n") {
			t.Errorf("the problem is %q, want one line about %s", problem, obstacle)
		}
		if minutes := recordsOf[*pinglog.MinuteRecord](recordsOfPlan(t, monitor)); len(minutes) != 1 {
			t.Errorf("%d minutes, want 1 in spite of the problem", len(minutes))
		}
		err = os.Remove(obstacle)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if problem := monitor.Problem(); problem != "" {
			t.Errorf("the problem %q still exists", problem)
		}
	})
}

func TestTheEndOfAMonitor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		directory := t.TempDir()
		computer := newTestComputer()
		monitor := startMonitor(t, directory, computer)
		switchTo(t, monitor, planOf("Office office.example.com"))
		// The latest ping is not written yet.
		time.Sleep(3 * time.Second)
		closeMonitor(t, monitor)
		closeMonitor(t, monitor)
		err := monitor.Switch(planOf("Office office.example.com"))
		if !errors.Is(err, errClosed) {
			t.Errorf("Switch after Close returns %v", err)
		}

		// The next monitor must continue the same minute.
		next := startMonitor(t, directory, computer)
		switchTo(t, next, planOf("Office office.example.com"))
		time.Sleep(time.Minute)
		minutes := recordsOf[*pinglog.MinuteRecord](recordsOfPlan(t, next))
		if len(minutes) != 1 || minutes[0].Targets[0].Sent < 60 {
			t.Errorf("the minutes are %+v, want one with the pings of both monitors", minutes)
		}
	})
}

func TestOpenWaitsForTheDataDirectory(t *testing.T) {
	options := Options{DataDirectory: t.TempDir(), RetroVersion: "1.0.0"}
	first, err := Open(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = Open(ctx, options)
	if !errors.Is(err, recorder.ErrLocked) {
		t.Errorf("the second monitor gets the error %v", err)
	}
	time.AfterFunc(20*time.Millisecond, func() { closeMonitor(t, first) })
	second, err := Open(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	closeMonitor(t, second)
}
