package main

import (
	"deriba/internal/sampler"
	"errors"
	"strings"
	"testing"
	"time"
)

// loopbackPings returns pings with these round-trip times. The time 0 means that the ping was lost.
func loopbackPings(roundTripTimesMilliseconds ...float64) []sampler.Ping {
	var pings []sampler.Ping
	for _, milliseconds := range roundTripTimesMilliseconds {
		ping := sampler.Ping{Outcome: sampler.OutcomeLost, Reason: sampler.ReasonNoAnswer}
		if milliseconds > 0 {
			ping = sampler.Ping{Outcome: sampler.OutcomeAnswered, RoundTripTime: time.Duration(milliseconds * float64(time.Millisecond))}
		}
		pings = append(pings, ping)
	}
	return pings
}

func TestFirstPingDelayFinding(t *testing.T) {
	delayedNotes := []string{
		"Firewall and VPN apps cause this delay by holding the first packet of new connections until they have examined it.",
		"With the probes TCPPing, DNS and Curl, all round-trip times include the delay, because these probes open a new connection for every measurement. " +
			"The other probes include it only in the first ping to a target after the recorder starts or the network changes.",
	}
	for _, testCase := range []struct {
		name                       string
		roundTripTimesMilliseconds []float64 // 0 means a lost ping
		wantText                   string
		wantNotes                  []string
	}{
		{
			name:                       "a first ping that a content filter held",
			roundTripTimesMilliseconds: []float64{14.2, 0.23, 0.21, 0.25, 0.22},
			wantText:                   "The first ping through a new socket was delayed. Its round-trip time to 127.0.0.1 was 14.2 ms, compared with a median of 0.230 ms for the following pings.",
			wantNotes:                  delayedNotes,
		},
		{
			name:                       "a first ping that is slower by less than the threshold",
			roundTripTimesMilliseconds: []float64{0.9, 0.23, 0.21, 0.25, 0.22},
			wantText:                   "The first ping through a new socket was not delayed. Its round-trip time to 127.0.0.1 was 0.900 ms, compared with a median of 0.230 ms for the following pings.",
		},
		{
			name:                       "a later ping that is slow does not count",
			roundTripTimesMilliseconds: []float64{0.2, 30, 0.21, 0.25, 0.22},
			wantText:                   "The first ping through a new socket was not delayed. Its round-trip time to 127.0.0.1 was 0.200 ms, compared with a median of 0.250 ms for the following pings.",
		},
		{name: "a lost ping", roundTripTimesMilliseconds: []float64{14.2, 0, 0.21, 0.25, 0.22}},
		{name: "too few pings", roundTripTimesMilliseconds: []float64{14.2, 0.2}},
	} {
		items, notes := firstPingDelayFinding(loopbackPings(testCase.roundTripTimesMilliseconds...))
		if testCase.wantText == "" {
			if len(items) != 0 || len(notes) != 0 {
				t.Errorf("%s: items %+v and notes %q, want none", testCase.name, items, notes)
			}
			continue
		}
		if len(items) != 1 || items[0].status != doctorOK || items[0].text != testCase.wantText {
			t.Errorf("%s: items %+v, want [ok] %s", testCase.name, items, testCase.wantText)
		}
		if strings.Join(notes, "\n") != strings.Join(testCase.wantNotes, "\n") {
			t.Errorf("%s: notes %q, want %q", testCase.name, notes, testCase.wantNotes)
		}
	}
}

// The ICMP section of the report contains the result, unless the loopback address cannot be pinged.
func TestDoctorReportsTheDelayOfTheFirstPing(t *testing.T) {
	original := measureLoopbackPings
	t.Cleanup(func() { measureLoopbackPings = original })
	home := t.TempDir()
	measureLoopbackPings = func() ([]sampler.Ping, error) {
		return loopbackPings(23.1, 0.22, 0.21, 0.24, 0.22), nil
	}
	section := checkICMPSockets(homeInvocation(home), nil)
	text := icmpSectionText(section)
	want := "[ok] The first ping through a new socket was delayed. Its round-trip time to 127.0.0.1 was 23.1 ms, compared with a median of 0.220 ms for the following pings."
	if !strings.Contains(text, want) || len(section.notes) != 2 {
		t.Fatalf("the section does not contain %q with two notes:\n%s\n%q", want, text, section.notes)
	}
	measureLoopbackPings = func() ([]sampler.Ping, error) { return nil, errors.New("cannot open an ICMP socket") }
	section = checkICMPSockets(homeInvocation(home), nil)
	if strings.Contains(icmpSectionText(section), "The first ping") || len(section.notes) != 0 {
		t.Fatalf("the section reports a first ping that it could not measure:\n%s", icmpSectionText(section))
	}
}

// The result depends on the software of this computer, so the test does not check the delay.
func TestFirstPingCheckMeasuresTheLoopbackAddress(t *testing.T) {
	pings, err := measureLoopbackPings()
	if err != nil {
		t.Fatal(err)
	}
	if len(pings) != firstPingCheckPingCount {
		t.Fatalf("%d pings, want %d", len(pings), firstPingCheckPingCount)
	}
	items, notes := firstPingDelayFinding(pings)
	t.Logf("pings %+v, items %+v, notes %q", pings, items, notes)
}
