package main

// The first packet that a new socket sends to an address can take longer than the following ones. Firewall
// and VPN apps on macOS cause this delay with content filters, which hold the first packet of each new
// connection until they have examined it. The recorder opens new sockets when it starts and after a change of
// the network. Checks over TCP or DNS open a new connection every time. Their results therefore include the
// delay.
//
// `deriba doctor` measures the delay instead of searching for such software, because a measurement is also
// possible inside the App Sandbox. It pings the loopback address, whose packets do not leave the computer.

import (
	"context"
	"fmt"
	"time"

	"deriba/internal/probe"
	"deriba/internal/record"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

const (
	firstPingCheckAddress = "127.0.0.1"
	// The first ping is compared with the median of the others.
	firstPingCheckPingCount      = 5
	firstPingCheckInterval       = 50 * time.Millisecond
	firstPingCheckTimeoutSeconds = "1"
	// firstPingDelayThresholdMilliseconds is the minimum difference that the check reports as a delay. Without
	// software that examines connections, the first ping to the loopback address takes less than 1 ms longer
	// than the others.
	firstPingDelayThresholdMilliseconds = 2
)

// measureLoopbackPings sends the pings through a new socket. Tests replace it.
var measureLoopbackPings = func() ([]sampler.Ping, error) {
	measurement, err := probe.Measure(context.Background(), probe.MeasurementRequest{
		ProbeType:     "ICMP",
		ProbeSettings: probe.Settings{"timeout": firstPingCheckTimeoutSeconds},
		Targets:       []probe.Target{{Identifier: "loopback", Host: firstPingCheckAddress}},
		PingCount:     firstPingCheckPingCount,
		Interval:      firstPingCheckInterval,
	})
	if err != nil {
		return nil, err
	}
	return measurement.Targets[0].Pings, nil
}

// checkFirstPingDelay returns the result of the check with its notes. If the loopback address cannot be
// pinged, it returns nothing, because the checks of the sockets already report that problem.
func checkFirstPingDelay() ([]doctorItem, []string) {
	pings, err := measureLoopbackPings()
	if err != nil {
		return nil, nil
	}
	return firstPingDelayFinding(pings)
}

// firstPingDelayFinding compares the first ping with the median of the following ones. It returns nothing if
// a ping was lost, because the comparison is then not reliable.
func firstPingDelayFinding(pings []sampler.Ping) ([]doctorItem, []string) {
	statistics := record.NewStatistics(pings)
	answerCount := statistics.Sent - statistics.Lost
	if len(pings) < 3 || answerCount < len(pings) {
		return nil, nil
	}
	firstMilliseconds := float64(pings[0].RoundTripTime) / float64(time.Millisecond)
	laterMedianMilliseconds := record.NewStatistics(pings[1:]).MedianMilliseconds
	times := fmt.Sprintf("Its round-trip time to %s was %s ms, compared with a median of %s ms for the following pings.",
		firstPingCheckAddress, textfmt.Milliseconds(firstMilliseconds), textfmt.Milliseconds(laterMedianMilliseconds))
	if firstMilliseconds-laterMedianMilliseconds < firstPingDelayThresholdMilliseconds {
		item := doctorItem{status: doctorOK, text: "The first ping through a new socket was not delayed. " + times}
		return []doctorItem{item}, nil
	}
	item := doctorItem{status: doctorOK, text: "The first ping through a new socket was delayed. " + times}
	notes := []string{
		"Firewall and VPN apps cause this delay by holding the first packet of new connections until they have examined it.",
		"With the probes TCPPing, DNS and Curl, all round-trip times include the delay, because these probes open a new connection for every measurement. " +
			"The other probes include it only in the first ping to a target after the recorder starts or the network changes.",
	}
	return []doctorItem{item}, notes
}
