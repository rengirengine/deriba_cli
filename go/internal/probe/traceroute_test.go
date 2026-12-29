package probe

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"deriba/internal/icmp"
)

func TestTracerouteSettings(t *testing.T) {
	targets := []Target{{Identifier: "a", Host: "192.0.2.1"}}
	for _, testCase := range []struct {
		settings Settings
		want     string
	}{
		{Settings{"maxhops": "0"}, `maxhops = "0" is not valid. Write a whole number from 1 to 64`},
		{Settings{"maxhops": "65"}, `maxhops = "65" is not valid. Write a whole number from 1 to 64`},
		{Settings{"maxhop": "9"}, `Traceroute probes do not have the setting "maxhop" (did you mean "maxhops"?)`},
		{Settings{"timeout": "soon"}, `timeout = "soon" is not valid. Write a number of seconds`},
		{Settings{"socket": "magic"}, `socket = "magic" is not valid`},
	} {
		err := ValidateSettings("Traceroute", testCase.settings, targets)
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("%v: err = %v, want it to contain %q", testCase.settings, err, testCase.want)
		}
	}
	if err := ValidateSettings("Traceroute", Settings{"maxhops": "64", "timeout": "0.5"}, targets); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	for _, typeName := range []string{"Traceroute", "Traceroute6"} {
		description, err := DescribeType(typeName)
		if err != nil || !description.MeasuresHops {
			t.Fatalf("%s must be described as a type that measures hops: %+v, %v", typeName, description, err)
		}
	}
	for _, typeName := range []string{"ICMP", "TCPPing", "DNS", "Curl"} {
		if description, _ := DescribeType(typeName); description.MeasuresHops {
			t.Fatalf("%s is described as a type that measures hops", typeName)
		}
	}
	// Errors of Traceroute6 probes must contain this type name.
	err := ValidateSettings("Traceroute6", Settings{"maxhop": "9"}, []Target{{Identifier: "a", Host: "2001:db8::1"}})
	if err == nil || !strings.Contains(err.Error(), "Traceroute6 probes") {
		t.Fatalf("Traceroute6: err = %v, want it to name Traceroute6 probes", err)
	}
}

func skipWithoutSocketForRouterReplies(t *testing.T, ipVersion int) {
	t.Helper()
	socket, err := icmp.Listen(icmp.ListenOptions{IPVersion: ipVersion, NeedsRouterReplies: true})
	if err != nil {
		t.Skipf("no ICMPv%d socket that receives the replies of routers on this machine: %v", ipVersion, err)
	}
	socket.Close()
}

func TestTracerouteOnTheLoopbackInterface(t *testing.T) {
	skipWithoutSocketForRouterReplies(t, 4)
	startedAt := time.Now()
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Traceroute",
		PingCount:     3,
		Interval:      50 * time.Millisecond,
		ProbeSettings: Settings{"timeout": "0.5"},
		Targets: []Target{
			{Identifier: "Local.One", Host: "127.0.0.1"},
			{Identifier: "Local.Two", Host: "localhost"},
			{Identifier: "Local.Unresolvable", Host: "no-such-host.invalid"},
		},
	})
	// The three targets are pinged in turn, 50 ms apart. The last sweep of the second target is the eighth turn.
	duration := time.Since(startedAt)
	if duration < 7*50*time.Millisecond || duration > 5*time.Second {
		t.Fatalf("three targets with 3 pings and turns of 50 ms took %v", duration)
	}
	for _, target := range measurement.Targets[:2] {
		requireAllAnswered(t, target, 200*time.Millisecond)
		requireAddress(t, target, "127.0.0.1")
		requireRouteWithoutRouters(t, target)
	}
	unresolvable := measurement.Targets[2]
	requireNoneAnswered(t, unresolvable)
	requireMessage(t, unresolvable, "cannot find the IP address of")
	if unresolvable.IsRouteMeasured {
		t.Fatalf("unresolvable host: %+v", unresolvable)
	}
	if !strings.Contains(strings.Join(measurement.Notes, " "), "socket") {
		t.Fatalf("notes do not say which socket was used: %v", measurement.Notes)
	}
}

// requireRouteWithoutRouters checks the route to a target on the loopback interface. This interface delivers
// requests with a time to live of 1, so the target is the first hop.
func requireRouteWithoutRouters(t *testing.T, target TargetMeasurement) {
	t.Helper()
	if !target.IsRouteMeasured || target.DestinationHopNumber != 1 || len(target.Routers) != 0 {
		t.Fatalf("got %+v, want a measured route with the target at hop 1", target)
	}
}

// skipWithoutIPv6Loopback skips the test if the loopback interface does not have the address ::1, for example
// in containers without IPv6.
func skipWithoutIPv6Loopback(t *testing.T) {
	t.Helper()
	connection, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skipf("the IPv6 loopback address ::1 is not available on this machine: %v", err)
	}
	connection.Close()
}

func TestTraceroute6OnTheLoopbackInterface(t *testing.T) {
	skipWithoutSocketForRouterReplies(t, 6)
	skipWithoutIPv6Loopback(t)
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Traceroute6",
		PingCount:     2,
		ProbeSettings: Settings{"timeout": "0.5"},
		Targets: []Target{
			{Identifier: "Local.Six", Host: "::1"},
			{Identifier: "Local.WrongVersion", Host: "127.0.0.1"},
		},
	})
	local := measurement.Targets[0]
	requireAllAnswered(t, local, 200*time.Millisecond)
	requireAddress(t, local, "::1")
	requireRouteWithoutRouters(t, local)
	wrongVersion := measurement.Targets[1]
	requireNoneAnswered(t, wrongVersion)
	requireMessage(t, wrongVersion, "not an IPv6 address")
	if !strings.Contains(strings.Join(measurement.Notes, " "), "ICMPv6 echo requests") {
		t.Fatalf("notes do not name ICMPv6: %v", measurement.Notes)
	}
}

func TestAMeasurementAfterTheEndOfItsContextDoesNotPing(t *testing.T) {
	skipWithoutSocketForRouterReplies(t, 4)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	measurement, err := Measure(ctx, requestTo("Traceroute", 2, "127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if target := measurement.Targets[0]; len(target.Pings) != 0 || target.IsRouteMeasured {
		t.Fatalf("got %+v, want a target without pings", target)
	}
}
