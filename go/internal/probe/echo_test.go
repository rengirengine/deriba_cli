package probe

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"deriba/internal/icmp"
)

func skipWithoutICMP(t *testing.T) {
	t.Helper()
	s, err := icmp.Listen(icmp.ListenOptions{IPVersion: 4})
	if err != nil {
		t.Skipf("no ICMP socket on this machine: %v", err)
	}
	s.Close()
}

func TestICMPOnTheLoopbackInterface(t *testing.T) {
	skipWithoutICMP(t)
	startedAt := time.Now()
	measurement := run(t, MeasurementRequest{
		ProbeType:     "ICMP",
		PingCount:     5,
		Interval:      50 * time.Millisecond,
		ProbeSettings: Settings{"timeout": "1"},
		// Both hosts resolve to 127.0.0.1. Each reply must still count for the target that was pinged.
		Targets: []Target{{Identifier: "Local.One", Host: "127.0.0.1"}, {Identifier: "Local.Two", Host: "localhost"}},
	})
	duration := time.Since(startedAt)
	if duration < 4*50*time.Millisecond || duration > 3*time.Second {
		t.Fatalf("5 pings 50 ms apart took %v", duration)
	}
	for _, target := range measurement.Targets {
		requireAllAnswered(t, target, 200*time.Millisecond)
		requireAddress(t, target, "127.0.0.1")
	}
	if !strings.Contains(strings.Join(measurement.Notes, " "), "socket") {
		t.Fatalf("notes do not say which socket was used: %v", measurement.Notes)
	}
}

func TestICMPMixedReachability(t *testing.T) {
	skipWithoutICMP(t)
	startedAt := time.Now()
	measurement := run(t, MeasurementRequest{
		ProbeType:     "ICMP",
		PingCount:     3,
		ProbeSettings: Settings{"timeout": "0.3"},
		Targets: []Target{
			{Identifier: "Up", Host: "127.0.0.1"},
			{Identifier: "Blackhole", Host: "192.0.2.1"}, // TEST-NET-1, never responds
			{Identifier: "Unresolvable", Host: "no-such-host.invalid"},
		},
	})
	duration := time.Since(startedAt)
	if duration > 5*time.Second {
		t.Fatalf("the measurement with timeouts of 0.3 s took %v", duration)
	}
	requireAllAnswered(t, measurement.Targets[0], 200*time.Millisecond)
	if environmentAnswersEveryAddress() {
		t.Log("this machine's network answers ICMP for every address (sandbox); the timeout path for 192.0.2.1 is not exercised here")
	} else {
		requireNoneAnswered(t, measurement.Targets[1])
	}
	requireNoneAnswered(t, measurement.Targets[2])
	requireMessage(t, measurement.Targets[2], "cannot find the IP address of")
}

// environmentAnswersEveryAddress returns true if 192.0.2.1 responds to an echo request. This address is
// reserved for documentation (TEST-NET-1), so only sandboxes that fake echo replies respond.
func environmentAnswersEveryAddress() bool {
	socket, err := icmp.Listen(icmp.ListenOptions{IPVersion: 4})
	if err != nil {
		return false
	}
	defer socket.Close()
	if socket.SendEchoRequest(net.IPAddr{IP: net.IPv4(192, 0, 2, 1)}, 4242, []byte("is-anyone-there")) != nil {
		return false
	}
	time.AfterFunc(500*time.Millisecond, func() { socket.Close() })
	for {
		reply, err := socket.ReceiveReply(make([]byte, 1500))
		if err != nil {
			return false
		}
		if reply.SequenceNumber == 4242 {
			return true
		}
	}
}

func TestSimultaneousMeasurementsDoNotMixReplies(t *testing.T) {
	skipWithoutICMP(t)
	const measurementCount = 4
	measurements := make([]Measurement, measurementCount)
	errs := make([]error, measurementCount)
	var workers sync.WaitGroup
	for index := range measurementCount {
		workers.Go(func() {
			request := requestTo("ICMP", 10, "127.0.0.1")
			request.Interval = 20 * time.Millisecond
			measurements[index], errs[index] = Measure(context.Background(), request)
		})
	}
	workers.Wait()
	// t.Fatalf must run in the goroutine of the test, so the results are checked after all measurements have
	// finished.
	for index, measurement := range measurements {
		if errs[index] != nil {
			t.Fatalf("measurement %d: %v", index+1, errs[index])
		}
		requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
	}
}

func TestICMPLargePacketAndTypeOfService(t *testing.T) {
	skipWithoutICMP(t)
	measurement := run(t, MeasurementRequest{
		ProbeType:     "ICMP",
		PingCount:     2,
		ProbeSettings: Settings{"packetsize": "1400", "tos": "16"},
		Targets:       []Target{{Identifier: "big", Host: "127.0.0.1"}},
	})
	requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
}
