package main

// This file simulates a computer for the tests of commands that read measurements. The recorder package
// writes the files, as it does for a real computer.

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/link"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/recorder"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

// testComputer describes the measurements of a computer between start and end.
type testComputer struct {
	start   time.Time
	end     time.Time
	targets []testTarget
	// networks contains the initial network and all later ones. If it is empty, the computer uses homeWiFi.
	networks []testNetwork
	sleeps   []testPeriod
	// readLink returns the link data of the minute that begins at the given time. If it is nil, the link is
	// unknown. Otherwise, start must be the beginning of a minute.
	readLink func(minuteStartedAt time.Time) link.Sample
}

type testTarget struct {
	identifier string
	host       string
	// address is the pinged address. If it is empty, host is used.
	address string
	// probeType is ICMP by default.
	probeType string
	// interval is one second by default.
	interval time.Duration
	// firstPingAfter is the time between the start and the first ping.
	firstPingAfter time.Duration
	ping           testPing
	// routers contains the routers on the route to the target, beginning with hop number 1.
	routers []testRouter
}

// testRouter is a router on the route to a target. It is pinged at testRouteInterval.
type testRouter struct {
	address string
	ping    testPing
}

const testRouteInterval = 5 * time.Second

// testNetwork is a network that the computer uses from a certain time on.
type testNetwork struct {
	since    time.Time
	document pinglog.NetworkDocument
}

// testPeriod includes its start but not its end.
type testPeriod struct {
	start time.Time
	end   time.Time
}

func (period testPeriod) contains(moment time.Time) bool {
	return !moment.Before(period.start) && moment.Before(period.end)
}

// minutesAfter returns a period whose start and end are given in minutes after a certain time.
func minutesAfter(moment time.Time, first float64, last float64) testPeriod {
	minutes := func(count float64) time.Duration {
		return time.Duration(count * float64(time.Minute))
	}
	return testPeriod{start: moment.Add(minutes(first)), end: moment.Add(minutes(last))}
}

// testPing sets the result of a ping. The number of the first ping to a target is 0. The methods return a
// testPing that changes the results in a certain period, for example:
//
//	answersAfter(12.5).silentIn(minutesAfter(start, 3, 5.5))
type testPing func(number int, ping *sampler.Ping)

// answersAfter returns a testPing with this round-trip time.
func answersAfter(milliseconds float64) testPing {
	return func(_ int, ping *sampler.Ping) {
		ping.Outcome = sampler.OutcomeAnswered
		ping.RoundTripTime = time.Duration(milliseconds * float64(time.Millisecond))
	}
}

func (behavior testPing) changedIn(period testPeriod, change testPing) testPing {
	return func(number int, ping *sampler.Ping) {
		behavior(number, ping)
		if period.contains(ping.SentAt) {
			change(number, ping)
		}
	}
}

func (behavior testPing) slowerIn(period testPeriod, milliseconds float64) testPing {
	return behavior.changedIn(period, answersAfter(milliseconds))
}

// silentIn marks all pings in the period as lost.
func (behavior testPing) silentIn(period testPeriod) testPing {
	return behavior.losingIn(period, 1)
}

// losingIn marks a ping in the period as lost if its number is a multiple of count.
func (behavior testPing) losingIn(period testPeriod, count int) testPing {
	return behavior.changedIn(period, func(number int, ping *sampler.Ping) {
		if number%count == 0 {
			ping.Outcome = sampler.OutcomeLost
			ping.Reason = sampler.ReasonNoAnswer
			ping.RoundTripTime = 0
		}
	})
}

// notSentIn marks all pings in the period as not sent. If the computer itself blocks them, the sampler
// discards them.
func (behavior testPing) notSentIn(period testPeriod, reason sampler.Reason, message string) testPing {
	outcome := sampler.OutcomeNotSent
	if reason == sampler.ReasonBlocked {
		outcome = sampler.OutcomeDiscarded
	}
	return behavior.changedIn(period, func(_ int, ping *sampler.Ping) {
		ping.Outcome = outcome
		ping.Reason = reason
		ping.Message = message
		ping.RoundTripTime = 0
	})
}

func homeWiFi() pinglog.NetworkDocument {
	interfaceName := "en0"
	isWiFi := true
	return pinglog.NetworkDocument{
		IsConnected:          true,
		InterfaceName:        &interfaceName,
		IsWiFi:               &isWiFi,
		GatewayAddresses:     []string{"192.168.1.1"},
		TunnelInterfaceNames: []string{},
		Description:          "IPv4 through en0 with the gateway 192.168.1.1",
	}
}

func noNetwork() pinglog.NetworkDocument {
	return pinglog.DescribeNetwork(sampler.Network{})
}

// install creates a home directory that contains the configuration and the measurements of the computer.
func (computer testComputer) install(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	writeConfig(t, home, computer.configuration())
	computer.record(t, dataDirectoryIn(home))
	return home
}

func dataDirectoryIn(home string) string {
	return filepath.Join(home, ".local", "share", "deriba")
}

func (computer testComputer) configuration() string {
	var text strings.Builder
	text.WriteString("*** Targets ***\nprobe = ICMP\n")
	latestGroup := ""
	for _, target := range computer.targets {
		group, name, _ := strings.Cut(target.identifier, ".")
		if group != latestGroup {
			fmt.Fprintf(&text, "\n+ %s\n", group)
			latestGroup = group
		}
		fmt.Fprintf(&text, "\n++ %s\nhost = %s\nprobe = %s\ninterval = %g\n", name, target.host, target.typeName(), target.pingInterval().Seconds())
	}
	return text.String()
}

func (target testTarget) typeName() string {
	return cmp.Or(target.probeType, "ICMP")
}

func (target testTarget) pingInterval() time.Duration {
	return cmp.Or(target.interval, time.Second)
}

func (target testTarget) document() pinglog.TargetDocument {
	_, title, _ := strings.Cut(target.identifier, ".")
	document := pinglog.TargetDocument{
		TargetIdentifier: target.identifier,
		Title:            title,
		Host:             target.host,
		ProbeType:        target.typeName(),
		IntervalSeconds:  target.pingInterval().Seconds(),
		Settings:         probe.MeasurementSettings(target.typeName(), probe.Settings{}, probe.Settings{}),
	}
	ipVersion := probe.FixedIPVersion(target.typeName(), probe.Settings{}, target.host)
	if ipVersion != 0 {
		document.IPVersion = &ipVersion
	}
	if len(target.routers) > 0 {
		interval := testRouteInterval.Seconds()
		document.RouteIntervalSeconds = &interval
	}
	return document
}

// record writes the measurements to a data directory, which can already contain earlier ones.
func (computer testComputer) record(t *testing.T, dataDirectory string) {
	t.Helper()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	options := recorder.Options{DataDirectory: dataDirectory, RetroVersion: version, Sync: safefile.Skip}
	opened, err := recorder.Open(options, computer.start)
	require(err)
	var documents []pinglog.TargetDocument
	for _, target := range computer.targets {
		documents = append(documents, target.document())
	}
	require(opened.Start(documents, computer.start))
	observations := computer.observe()
	for minuteStartedAt := computer.start; minuteStartedAt.Before(computer.end); minuteStartedAt = minuteStartedAt.Add(time.Minute) {
		batchEnd := minuteStartedAt.Add(time.Minute)
		isOver := !batchEnd.After(computer.end)
		if !isOver {
			batchEnd = computer.end
		}
		if computer.isAsleepAt(batchEnd.Add(-time.Nanosecond)) {
			// The recorder also sleeps.
			continue
		}
		count, _ := slices.BinarySearchFunc(observations, batchEnd, func(observed observedAt, moment time.Time) int {
			return observed.at.Compare(moment)
		})
		batch := pinglog.Batch{Networks: computer.networkDetails(), CompleteUntil: batchEnd}
		for _, observed := range observations[:count] {
			batch.Observations = append(batch.Observations, observed.observation)
		}
		observations = observations[count:]
		if computer.readLink != nil && isOver && !computer.isAsleepAt(minuteStartedAt) {
			reading := pinglog.LinkReading{MinuteStartedAt: minuteStartedAt, Sample: computer.readLink(minuteStartedAt)}
			batch.LinkReadings = append(batch.LinkReadings, reading)
		}
		require(opened.Receive(batch, batchEnd))
	}
	require(opened.Close())
}

func (computer testComputer) isAsleepAt(moment time.Time) bool {
	return slices.ContainsFunc(computer.sleeps, func(sleep testPeriod) bool {
		return sleep.contains(moment)
	})
}

func networkOf(document pinglog.NetworkDocument) sampler.Network {
	if !document.IsConnected {
		return sampler.Network{}
	}
	return sampler.Network{IPv4: document.Description}
}

func (computer testComputer) allNetworks() []testNetwork {
	if len(computer.networks) == 0 {
		return []testNetwork{{since: computer.start, document: homeWiFi()}}
	}
	return computer.networks
}

func (computer testComputer) networkDetails() map[sampler.Network]pinglog.NetworkDocument {
	details := map[sampler.Network]pinglog.NetworkDocument{}
	for _, network := range computer.allNetworks() {
		details[networkOf(network.document)] = network.document
	}
	return details
}

type observedAt struct {
	at          time.Time
	observation sampler.Observation
}

// observe returns all observations in chronological order.
func (computer testComputer) observe() []observedAt {
	var observations []observedAt
	add := func(at time.Time, observation sampler.Observation) {
		observations = append(observations, observedAt{at: at, observation: observation})
	}
	for _, network := range computer.allNetworks() {
		add(network.since, sampler.NetworkChange{At: network.since, Network: networkOf(network.document)})
	}
	for _, sleep := range computer.sleeps {
		add(sleep.end, sampler.Pause{StartedAt: sleep.start, EndedAt: sleep.end, Cause: sampler.PausedBySleep})
	}
	for _, target := range computer.targets {
		if len(target.routers) > 0 {
			add(computer.start, sampler.RouteLength{
				TargetIdentifier:     target.identifier,
				At:                   computer.start,
				RouterCount:          len(target.routers),
				DestinationHopNumber: len(target.routers) + 1,
			})
		}
		for _, ping := range computer.pings(target.firstPingAfter, target.pingInterval(), target.ping) {
			ping.TargetIdentifier = target.identifier
			ping.Address = cmp.Or(target.address, target.host)
			add(ping.SentAt, ping)
		}
		for index, router := range target.routers {
			for _, ping := range computer.pings(0, testRouteInterval, router.ping) {
				ping.TargetIdentifier = target.identifier
				ping.HopNumber = index + 1
				if ping.Outcome == sampler.OutcomeAnswered {
					ping.Address = router.address
				}
				add(ping.SentAt, ping)
			}
		}
	}
	slices.SortStableFunc(observations, func(first observedAt, second observedAt) int {
		return first.at.Compare(second.at)
	})
	return observations
}

// pings returns the pings of a target or router. It omits those during sleep.
func (computer testComputer) pings(firstPingAfter time.Duration, interval time.Duration, behavior testPing) []sampler.Ping {
	var pings []sampler.Ping
	number := 0
	for sentAt := computer.start.Add(firstPingAfter); sentAt.Before(computer.end); sentAt = sentAt.Add(interval) {
		if !computer.isAsleepAt(sentAt) {
			ping := sampler.Ping{SentAt: sentAt, Interval: interval, Position: number}
			behavior(number, &ping)
			pings = append(pings, ping)
		}
		number++
	}
	return pings
}

func TestTheInventedComputerHasItsMeasurements(t *testing.T) {
	start := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
	outage := minutesAfter(start, 10, 12.5)
	computer := testComputer{
		start: start,
		end:   start.Add(time.Hour),
		targets: []testTarget{
			{identifier: "Local.Router", host: "_gateway", address: "192.168.1.1", ping: answersAfter(3)},
			{
				identifier: "Internet.A",
				host:       "192.0.2.1",
				interval:   5 * time.Second,
				ping:       answersAfter(12.5).silentIn(outage).losingIn(minutesAfter(start, 50, 51), 6),
				routers:    []testRouter{{address: "192.168.1.1", ping: answersAfter(2)}, {address: "203.0.113.1", ping: answersAfter(9)}},
			},
		},
		sleeps: []testPeriod{minutesAfter(start, 20, 30)},
	}
	home := computer.install(t)
	requireSuccess(t, runCLI(t, home, "config", "check"))
	store := history.NewStore(dataDirectoryIn(home), nil)
	summary, err := store.SummarizeTarget("Internet.A", start, start.Add(time.Hour), start.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// The computer was awake for 50 minutes with 12 pings each. Two lost pings are not part of the outage.
	if summary.Sent != 600 || summary.Lost != 30+2 || summary.Address != "192.0.2.1" {
		t.Errorf("the target has %+v, want 600 pings to 192.0.2.1 and 32 lost ones", summary)
	}
	for hopNumber := 1; hopNumber <= 2; hopNumber++ {
		router, err := store.SummarizeRouter("Internet.A", hopNumber, start, start.Add(time.Hour), start.Add(2*time.Hour))
		if err != nil || router.Sent == 0 {
			t.Errorf("the router %d has %d pings and the error %v", hopNumber, router.Sent, err)
		}
	}
	archive, err := pinglog.ReadSilences(dataDirectoryIn(home), start)
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.Silences) != 1 || archive.Silences[0].StartedUnixSeconds != pinglog.UnixSeconds(outage.start) {
		t.Errorf("the silences are %+v, want the one at %v", archive.Silences, outage.start)
	}
}
