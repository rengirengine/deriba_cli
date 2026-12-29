package probe

// The tests in this file measure servers on the loopback address with the real clock and real sockets.

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"deriba/internal/sampler"
)

var twentyTimesPerSecond = sampler.FixedPace(50 * time.Millisecond)

// limitedTarget returns a target with a PingCount of 3.
func limitedTarget(identifier string, host string, settings Settings) SampledTarget {
	return SampledTarget{
		Target:    Target{Identifier: identifier, Host: host, Settings: settings},
		Pace:      twentyTimesPerSecond,
		PingCount: 3,
	}
}

func measureLimitedPlan(t *testing.T, plan SamplingPlan) []sampler.Observation {
	t.Helper()
	sampling, err := NewSampling(plan)
	if err != nil {
		t.Fatal(err)
	}
	return observe(sampling, 30*time.Second)
}

// requireAnswers checks that the address responded to all three pings to the target within a second.
func requireAnswers(t *testing.T, observations []sampler.Observation, identifier string, address string) {
	t.Helper()
	pings := pingsTo(observations, identifier, 0)
	requireOutcomes(t, pings, map[string]int{"answered": 3})
	for _, ping := range pings {
		if ping.Address != address || ping.RoundTripTime <= 0 || ping.RoundTripTime > time.Second {
			t.Errorf("a ping to %s took %v to %s, want less than a second to %s", identifier, ping.RoundTripTime, ping.Address, address)
		}
	}
}

// requireFailures checks that all three pings to the target have the outcome, and that the first one has the
// message.
func requireFailures(t *testing.T, observations []sampler.Observation, identifier string, outcome string, message string) {
	t.Helper()
	pings := pingsTo(observations, identifier, 0)
	requireOutcomes(t, pings, map[string]int{outcome: 3})
	if !strings.Contains(pings[0].Message, message) {
		t.Errorf("the message of a ping to %s is %q, want %q", identifier, pings[0].Message, message)
	}
}

func TestSampledEchoRequestsOverIPv6(t *testing.T) {
	skipWithoutICMPv6Socket(t)
	requireAnswers(t, measureLimitedPlan(t, planOf("ICMPv6", limitedTarget("a", "::1", nil))), "a", "::1")
}

// Checks do not use sendEchoRequest, but the reports must contain them as well.
func TestTheReportsContainTheChecksThatStart(t *testing.T) {
	target := limitedTarget("a", "127.0.0.1", Settings{"port": closedPort(t)})
	sampling, err := NewSampling(planOf("TCPPing", target))
	if err != nil {
		t.Fatal(err)
	}
	var reports []SamplingReport
	sampling.Run(context.Background(), func(report SamplingReport) {
		reports = append(reports, report)
	})
	if ended := endedPings(t, reports); len(ended) != 3 {
		t.Errorf("the checks %+v started and ended, want 3", ended)
	}
}

// closedPort returns a TCP port on which no program is listening.
func closedPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
	return portOf(listener.Addr())
}

func portOf(address net.Addr) string {
	return strconv.Itoa(address.(*net.TCPAddr).Port)
}

func TestSampledQueries(t *testing.T) {
	const noSuchName = 3
	answering := startFakeDNSServer(t, func(query []byte, n int) ([][]byte, time.Duration) {
		return [][]byte{answer(query, binary.BigEndian.Uint16(query), 0)}, 0
	})
	failing := startFakeDNSServer(t, func(query []byte, n int) ([][]byte, time.Duration) {
		return [][]byte{answer(query, binary.BigEndian.Uint16(query), noSuchName)}, 0
	})
	silent := startFakeDNSServer(t, func(query []byte, n int) ([][]byte, time.Duration) {
		return nil, 0
	})
	observations := measureLimitedPlan(t, planOf("DNS",
		limitedTarget("answering", "127.0.0.1", Settings{"port": answering.port()}),
		limitedTarget("failing", "127.0.0.1", Settings{"port": failing.port(), "require_noerror": "yes"}),
		limitedTarget("silent", "127.0.0.1", Settings{"port": silent.port(), "timeout": "0.1"}),
	))
	requireAnswers(t, observations, "answering", "127.0.0.1")
	requireFailures(t, observations, "failing", "lost wrong_answer", "responded with NXDOMAIN to the query for . (require_noerror = yes)")
	requireFailures(t, observations, "silent", "lost no_answer", "did not respond: ")
}

func TestSampledWebPages(t *testing.T) {
	pages := http.NewServeMux()
	pages.HandleFunc("/good", func(writer http.ResponseWriter, request *http.Request) {
		io.WriteString(writer, "welcome")
	})
	pages.HandleFunc("/overloaded", func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "welcome", http.StatusServiceUnavailable)
	})
	server := httptest.NewServer(pages)
	defer server.Close()
	host := server.Listener.Addr().String()
	observations := measureLimitedPlan(t, planOf("Curl",
		limitedTarget("good", host, Settings{"urlformat": "http://%host%/good", "expect": "welcome"}),
		limitedTarget("missing", host, Settings{"urlformat": "http://%host%/missing"}),
		limitedTarget("overloaded", host, Settings{"urlformat": "http://%host%/overloaded", "expect": "welcome"}),
		limitedTarget("changed", host, Settings{"urlformat": "http://%host%/good", "expect": "hello"}),
	))
	requireAnswers(t, observations, "good", "127.0.0.1")
	requireAnswers(t, observations, "missing", "127.0.0.1")
	requireFailures(t, observations, "overloaded", "lost wrong_answer", "the server responded with the HTTP status 503 to the request for http://"+host+"/overloaded")
	requireFailures(t, observations, "changed", "lost wrong_answer", `does not contain the text "hello"`)
}

// The server accepts the connection but does not respond to the TLS handshake. The client must close the
// connection at the timeout. Otherwise, each check would leave an open connection.
func TestAWebServerThatStaysSilent(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	clientHasClosed := make(chan struct{})
	go func() {
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		defer connection.Close()
		// The read ends when the client closes the connection.
		_, _ = io.Copy(io.Discard, connection)
		close(clientHasClosed)
	}()
	target := limitedTarget("a", listener.Addr().String(), Settings{"urlformat": "https://%host%/", "timeout": "0.1"})
	target.PingCount = 1
	pings := pingsTo(measureLimitedPlan(t, planOf("Curl", target)), "a", 0)
	requireOutcomes(t, pings, map[string]int{"lost no_answer": 1})
	select {
	case <-clientHasClosed:
	case <-time.After(10 * time.Second):
		t.Error("the connection is still open")
	}
}

// The computer may be offline during this test.
func TestASamplingWithoutALimit(t *testing.T) {
	skipWithoutICMP(t)
	target := limitedTarget("a", "127.0.0.1", nil)
	target.PingCount = 0
	sampling, err := NewSampling(planOf("ICMP", target))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var observations []sampler.Observation
	sampling.Run(ctx, func(report SamplingReport) {
		observations = append(observations, report.Observations...)
		hasNetwork := len(observationsOf[sampler.NetworkChange](observations)) > 0
		if hasNetwork && len(pingsTo(observations, "a", 0)) >= 5 {
			cancel()
		}
	})
	if changes := observationsOf[sampler.NetworkChange](observations); len(changes) != 1 || changes[0].Network.String() == "" {
		t.Errorf("got the changes %+v, want the network at the start", changes)
	}
	pings := pingsTo(observations, "a", 0)
	if len(pings) < 5 {
		t.Errorf("got %d pings, want at least 5", len(pings))
	}
	for _, ping := range pings {
		if ping.Outcome != sampler.OutcomeAnswered && ping.Reason != sampler.ReasonStopped {
			t.Errorf("got the ping %+v, want an answer", ping)
		}
	}
}
