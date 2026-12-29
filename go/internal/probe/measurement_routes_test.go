package probe

import (
	"context"
	"errors"
	"net"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

func TestAMeasurementOfARoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 3
		computer.changeReply = func(reply *icmp.Reply) {
			isFromSecondRouter := reply.From.Equal(routerAtHop(2))
			if isFromSecondRouter {
				reply.RequestDestination = net.IPv4zero
			}
		}
		measurement := computer.measureRequest(context.Background(), t, requestTo("Traceroute", 3, firstAddress, "2001:db8::1"))
		// The two targets are pinged alternately, one second apart.
		if duration := time.Since(computer.startedAt); duration < 4*time.Second || duration > 6*time.Second {
			t.Errorf("the measurement took %v, want about 5 s", duration)
		}
		target := measurement.Targets[0]
		requirePings(t, "the target", target.Pings, "20 20 20")
		if !target.IsRouteMeasured || target.DestinationHopNumber != 4 || len(target.Routers) != 3 {
			t.Fatalf("got %+v, want 3 routers and the target at hop 4", target)
		}
		for index, wantPings := range []string{"1 1 1", "lost lost lost", "3 3 3"} {
			router := target.Routers[index]
			requirePings(t, "router "+routerAtHop(index+1).String(), router.Pings, wantPings)
			isAnswering := index != 1
			hasAddress := router.Pings[0].Address == routerAtHop(index+1).String()
			if router.HopNumber != index+1 || hasAddress != isAnswering {
				t.Errorf("router %d: got %+v, want the hop number %d and an address: %v", index+1, router, index+1, isAnswering)
			}
		}
		// The route to a host without an address is not measured.
		withoutAddress := measurement.Targets[1]
		requirePings(t, "the host without an IPv4 address", withoutAddress.Pings, "not_sent not_sent not_sent")
		if withoutAddress.IsRouteMeasured || withoutAddress.Pings[0].Reason != sampler.ReasonNoAddress {
			t.Errorf("got %+v for a host without an IPv4 address", withoutAddress)
		}
	})
}

func TestAMeasurementOfASilentRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		target := computer.measureRequest(context.Background(), t, requestTo("Traceroute", 2, silentAddress)).Targets[0]
		requirePings(t, "the target", target.Pings, "lost lost")
		if !target.IsRouteMeasured || len(target.Routers) != 0 || target.DestinationHopNumber != 0 {
			t.Errorf("got %+v, want a measured route without routers", target)
		}
	})
}

// The computer connects to its network 3 seconds after the start of the measurement. The pings to the routers
// have already ended without an address by then.
func TestTheGatewayAppearsDuringAMeasurement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 2
		useGateways(t, func(int) (net.IPAddr, error) {
			if time.Since(computer.startedAt) < 3*time.Second {
				return net.IPAddr{}, errors.New("the computer does not have a default gateway")
			}
			return net.IPAddr{IP: net.ParseIP(routerAddress)}, nil
		})
		gateway := computer.measureRequest(context.Background(), t, requestTo("Traceroute", 12, firstAddress, GatewayHost)).Targets[1]
		if gateway.IsRouteMeasured || len(gateway.Pings) != 12 || gateway.Pings[11].Reason != sampler.ReasonNoAddress {
			t.Errorf("got %+v, want a target without an address and without a route", gateway)
		}
	})
}

// The second target is pinged one second after the first one.
func TestACanceledMeasurementDoesNotReachTheRouteOfALaterTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 3
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		targets := computer.measureRequest(ctx, t, requestTo("Traceroute", 3, firstAddress, secondAddress)).Targets
		if !targets[0].IsRouteMeasured || targets[1].IsRouteMeasured {
			t.Errorf("got %+v, want the route to the first target alone", targets)
		}
	})
}

// All pings fail because of an outage. The routers cannot respond, but the measurement tried to find them.
func TestAMeasurementDuringAnOutage(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		sendError  error
		wantPings  string
		wantReason sampler.Reason
	}{
		{"no network", syscall.ENETUNREACH, "not_sent not_sent not_sent", sampler.ReasonNoRoute},
		// macOS also returns this error for packets that it rejects itself (see reasonOfUnreachableHost).
		{
			"a router without power",
			sendError(&net.UDPAddr{IP: net.ParseIP(firstAddress)}, syscall.EHOSTUNREACH),
			"discarded discarded discarded",
			sampler.ReasonBlocked,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				computer := newMemoryComputer(t)
				computer.sendErrors[firstAddress] = testCase.sendError
				target := computer.measureRequest(context.Background(), t, requestTo("Traceroute", 3, firstAddress)).Targets[0]
				requirePings(t, "the target", target.Pings, testCase.wantPings)
				if !target.IsRouteMeasured || target.Pings[2].Reason != testCase.wantReason || target.Pings[2].Message == "" {
					t.Errorf("got %+v, want the reason %s and a measured route", target, testCase.wantReason)
				}
			})
		})
	}
}

// Linux requires more privileges for the socket that receives the replies of the routers than for the socket
// that pings the target.
func TestAMeasurementWithoutThePermissionToMeasureTheRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.openError = func(options icmp.ListenOptions) error {
			if options.NeedsRouterReplies {
				return syscall.EPERM
			}
			return nil
		}
		measurement := computer.measureRequest(context.Background(), t, requestTo("Traceroute", 3, firstAddress))
		requirePings(t, "the target", measurement.Targets[0].Pings, "20 20 20")
		if measurement.Targets[0].IsRouteMeasured {
			t.Errorf("got %+v, want a target without a route", measurement.Targets[0])
		}
		if notes := strings.Join(measurement.Notes, "\n"); !strings.Contains(notes, "could not open an ICMPv4 socket: "+syscall.EPERM.Error()) {
			t.Errorf("the notes %q do not contain the error of the socket", measurement.Notes)
		}
	})
}

// The measurement ends during its first sweep, before the length of the route is known.
func TestACanceledMeasurementKeepsTheRoutersThatAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 3
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		target := computer.measureRequest(ctx, t, requestTo("Traceroute", 3, silentAddress)).Targets[0]
		requirePings(t, "the target", target.Pings, "discarded")
		if len(target.Routers) != 3 {
			t.Errorf("got %+v, want the 3 routers that answered", target)
		}
	})
}

// The last router before the target does not respond. It still belongs to the route, because the target
// responds at the next hop.
func TestAMeasurementKeepsASilentLastRouter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 3
		computer.changeReply = func(reply *icmp.Reply) {
			isFromLastRouter := reply.From.Equal(routerAtHop(3))
			if isFromLastRouter {
				reply.RequestDestination = net.IPv4zero
			}
		}
		target := computer.measureRequest(context.Background(), t, requestTo("Traceroute", 2, firstAddress)).Targets[0]
		if len(target.Routers) != 3 || target.DestinationHopNumber != 4 {
			t.Fatalf("got %+v, want 3 routers before the target at hop 4", target)
		}
		requirePings(t, "router 3", target.Routers[2].Pings, "lost lost")
	})
}

// The measurement ends after the second ping to the second target, but before the second sweep over its
// routers. This must not appear as packet loss at the routers, so each router counts only its own pings.
func TestTheRoutersOfACanceledMeasurementCountTheirOwnPings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 2
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer cancel()
		target := computer.measureRequest(ctx, t, requestTo("Traceroute", 10, firstAddress, secondAddress)).Targets[1]
		if len(target.Routers) != 2 {
			t.Fatalf("got %+v, want 2 routers", target)
		}
		requirePings(t, "router 1", target.Routers[0].Pings, "1")
		requirePings(t, "router 2", target.Routers[1].Pings, "2")
	})
}
