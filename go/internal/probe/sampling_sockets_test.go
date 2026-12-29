package probe

import (
	"errors"
	"net"
	"strconv"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

func TestABrokenSocketIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[firstAddress] = 400 * time.Millisecond
		computer.after(2200*time.Millisecond, func() { computer.sockets[0].failure <- errors.New("the socket broke") })
		pings := pingsTo(computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress)), 5500*time.Millisecond), "a", 0)
		requireOutcomes(t, pings, map[string]int{"answered": 5, "discarded blocked": 1})
		if pings[2].Message != "cannot receive the responses to the echo requests: the socket broke" {
			t.Errorf("the message of the discarded ping is %q", pings[2].Message)
		}
		if len(computer.sockets) != 2 || !computer.sockets[0].isClosed() {
			t.Errorf("%d sockets were opened, want 2, of which the first is closed", len(computer.sockets))
		}
	})
}

// Without a permission to receive, the pings must not appear as an outage.
func TestSocketsThatNeverReceive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		sampling := computer.newSampling(t, planOf("ICMP", pingedHost("a", firstAddress), pingedHost("b", secondAddress)))
		sampling.openSocket = func(options icmp.ListenOptions) (echoSocket, error) {
			socket, err := computer.openSocket(options)
			socket.(*memorySocket).failure <- errors.New("not permitted")
			return socket, err
		}
		observations := observe(sampling, 4500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"discarded blocked": 5})
		requireOutcomes(t, pingsTo(observations, "b", 0), map[string]int{"discarded blocked": 5})
	})
}

func TestASocketThatCannotBeOpened(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.openError = func(icmp.ListenOptions) error { return syscall.EPERM }
		computer.after(2500*time.Millisecond, func() { computer.openError = nil })
		pings := pingsTo(computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress)), 4500*time.Millisecond), "a", 0)
		requireOutcomes(t, pings, map[string]int{"discarded blocked": 3, "answered": 2})
		if pings[0].Message != syscall.EPERM.Error() {
			t.Errorf("the message of the discarded ping is %q", pings[0].Message)
		}
	})
}

// For a while, the source address of the socket cannot reach the target "missing". The other target shares
// the socket, and its replies must still be received there.
func TestAMissingSourceAddressDoesNotCostTheAnswersOfOtherTargets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.sendErrors[secondAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(secondAddress)}, syscall.EADDRNOTAVAIL)
		computer.after(3500*time.Millisecond, func() { delete(computer.sendErrors, secondAddress) })
		observations := computer.measure(t, planOf("ICMP", pingedHost("other", firstAddress), pingedHost("missing", secondAddress)), 6500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "other", 0), map[string]int{"answered": 7})
		requireOutcomes(t, pingsTo(observations, "missing", 0), map[string]int{"not_sent no_route": 4, "answered": 3})
		if len(computer.sockets) != 5 {
			t.Fatalf("%d sockets were opened, want another one after each of the 4 errors", len(computer.sockets))
		}
		for _, socket := range computer.sockets {
			if !socket.isClosed() {
				t.Error("a socket is still open")
			}
		}
	})
}

// The source address of the sockets does not exist at the start.
func TestASocketThatCannotOpenItsSendersIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.senderError = syscall.EADDRNOTAVAIL
		computer.after(5*time.Second, func() { computer.senderError = nil })
		target := pingedHost("a", firstAddress)
		target.RoutePace = everySecond
		observations := computer.measure(t, planOf("ICMP", target), 12500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"answered": 13})
		routerSocketCount := 0
		for _, socket := range computer.sockets {
			if socket.options.NeedsRouterReplies {
				routerSocketCount++
			}
		}
		// The sampler searches for the route at the start, after the first response of the target and 10 seconds
		// later.
		if routerSocketCount != 3 {
			t.Errorf("%d sockets were opened for the replies of routers, want one for each of the 3 searches", routerSocketCount)
		}
		lengths := observationsOf[sampler.RouteLength](observations)
		if len(lengths) == 0 || lengths[len(lengths)-1].DestinationHopNumber != 1 {
			t.Errorf("got the lengths %+v, want the target at the first hop in the end", lengths)
		}
	})
}

func TestTheRouteToATarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.routerCount = 3
		target := pingedHost("a", firstAddress)
		target.RoutePace = everySecond
		observations := computer.measure(t, planOf("ICMP", target), 5500*time.Millisecond)
		lengths := observationsOf[sampler.RouteLength](observations)
		if len(lengths) != 1 || lengths[0].RouterCount != 3 || lengths[0].DestinationHopNumber != 4 {
			t.Fatalf("got the lengths %+v, want 3 routers before the target", lengths)
		}
		for hopNumber := 1; hopNumber <= 3; hopNumber++ {
			pings := pingsTo(observations, "a", hopNumber)
			requireOutcomes(t, pings, map[string]int{"answered": 6})
			roundTripTime := time.Duration(hopNumber) * time.Millisecond
			if pings[0].Address != routerAtHop(hopNumber).String() || pings[0].RoundTripTime != roundTripTime {
				t.Errorf("the hop %d answered from %s after %v", hopNumber, pings[0].Address, pings[0].RoundTripTime)
			}
		}
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"answered": 6})
	})
}

// On Linux, the socket for the replies of routers requires more privileges than the socket for echo replies.
func TestATargetWithoutThePermissionToMeasureItsRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		target := pingedHost("a", firstAddress)
		target.RoutePace = everySecond
		sampling := computer.newSampling(t, planOf("ICMP", target))
		sampling.openSocket = func(options icmp.ListenOptions) (echoSocket, error) {
			if options.NeedsRouterReplies {
				return nil, syscall.EPERM
			}
			return computer.openSocket(options)
		}
		requireOutcomes(t, pingsTo(observe(sampling, 4500*time.Millisecond), "a", 0), map[string]int{"answered": 5})
	})
}

// The socket also receives replies to other programs and late replies to earlier pings.
func TestAReplyMustMatchItsPing(t *testing.T) {
	cases := map[string]struct {
		changeReply func(reply *icmp.Reply)
		want        string
	}{
		"the reply to the ping": {func(reply *icmp.Reply) {}, "answered"},
		"another program":       {func(reply *icmp.Reply) { reply.Payload[7]++ }, "lost no_answer"},
		"another ping":          {func(reply *icmp.Reply) { reply.Payload[15]++ }, "lost no_answer"},
		"another target":        {func(reply *icmp.Reply) { reply.RequestDestination = net.ParseIP(secondAddress) }, "lost no_answer"},
		"an unknown number":     {func(reply *icmp.Reply) { reply.SequenceNumber += 100 }, "lost no_answer"},
		"a payload cut short":   {func(reply *icmp.Reply) { reply.Payload = reply.Payload[:10] }, "answered"},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				computer := newMemoryComputer(t)
				computer.changeReply = testCase.changeReply
				target := pingedHost("a", firstAddress)
				target.PingCount = 2
				pings := pingsTo(computer.measure(t, planOf("ICMP", target), time.Minute), "a", 0)
				requireOutcomes(t, pings, map[string]int{testCase.want: 2})
			})
		})
	}
}

func TestPayloadsOfEachSize(t *testing.T) {
	for _, packetSize := range []int{0, 4, 8, 15, 16, 1400} {
		t.Run(strconv.Itoa(packetSize), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				computer := newMemoryComputer(t)
				computer.changeReply = func(reply *icmp.Reply) {
					if len(reply.Payload) != packetSize {
						t.Errorf("the payload has %d bytes, want %d", len(reply.Payload), packetSize)
					}
				}
				target := pingedHost("a", firstAddress)
				target.PingCount = 2
				plan := planOf("ICMP", target)
				plan.Probes[0].ProbeSettings = Settings{"packetsize": strconv.Itoa(packetSize)}
				pings := pingsTo(computer.measure(t, plan, time.Minute), "a", 0)
				requireOutcomes(t, pings, map[string]int{"answered": 2})
			})
		})
	}
}

// The sequence numbers have 16 bits and start again after 65,536 pings.
func TestTheSequenceNumbersStartAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		target := pingedHost("a", firstAddress)
		target.PingCount = 70000
		target.Pace = sampler.FixedPace(100 * time.Millisecond)
		pings := pingsTo(computer.measure(t, planOf("ICMP", target), 3*time.Hour), "a", 0)
		requireOutcomes(t, pings, map[string]int{"answered": 70000})
	})
}

// macOS returns the same error for packets that it rejects and for a router that does not respond. The
// meaning depends on whether a destination of the same kind has responded before.
func TestAnUnreachableHostOnMacOS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		// The permission for the local network is missing from the start. The internet connection fails after 2.5
		// seconds. Later, the computer moves to another network with a VPN that blocks the traffic.
		computer.sendErrors[routerAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(routerAddress)}, syscall.EHOSTUNREACH)
		computer.after(2500*time.Millisecond, func() {
			computer.sendErrors[firstAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(firstAddress)}, syscall.EHOSTUNREACH)
		})
		computer.after(7500*time.Millisecond, func() { computer.network = officeNetwork })
		observations := computer.measure(t, planOf("ICMP", pingedHost("router", routerAddress), pingedHost("internet", firstAddress)), 14500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "router", 0), map[string]int{"discarded blocked": 15})
		requireOutcomes(t, pingsTo(observations, "internet", 0), map[string]int{
			"answered": 3, "lost no_answer": 8, "discarded blocked": 4,
		})
	})
}

// The tunnel of a VPN supports only IPv4, and its kill switch blocks IPv6 although the network has an IPv6
// route. Responses over IPv4 do not prove that IPv6 packets are permitted.
func TestAVPNThatBlocksIPv6(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		const ipv6Address = "2001:db8::1"
		computer.sendErrors[ipv6Address] = sendError(&net.UDPAddr{IP: net.ParseIP(ipv6Address)}, syscall.EHOSTUNREACH)
		plan := planOf("ICMP", pingedHost("over IPv4", firstAddress))
		plan.Probes = append(plan.Probes, SampledProbe{
			ProbeType: "ICMPv6",
			Targets:   []SampledTarget{pingedHost("over IPv6", ipv6Address)},
		})
		observations := computer.measure(t, plan, 4500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "over IPv4", 0), map[string]int{"answered": 5})
		requireOutcomes(t, pingsTo(observations, "over IPv6", 0), map[string]int{"discarded blocked": 5})
	})
}

// The router fails after 2.5 seconds, but the computer remains connected to the switch. The IPv6 route
// expires later, because the router no longer announces it. The errors must still count as part of the
// outage.
func TestAnOutageInWhichIPv6Expires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.network.IPv6 = IPVersionDescription{ReachesInternet: true, InterfaceName: "en0"}
		computer.after(2500*time.Millisecond, func() {
			computer.sendErrors[firstAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(firstAddress)}, syscall.EHOSTUNREACH)
		})
		computer.after(7500*time.Millisecond, func() { computer.network = homeNetwork })
		observations := computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress)), 14500*time.Millisecond)
		if changes := observationsOf[sampler.NetworkChange](observations); len(changes) != 2 {
			t.Errorf("got the changes %+v, want the first network and the change", changes)
		}
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"answered": 3, "lost no_answer": 12})
	})
}

// The same address can be on the local network at home, but not in the office. The internet connection of the
// office fails after 9.5 seconds, after destinations outside the local network have responded there.
func TestTheKindOfADestinationDependsOnTheNetwork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		networksAtHome := localNetworks()
		localNetworks = func() []*net.IPNet {
			computer.mutex.Lock()
			defer computer.mutex.Unlock()
			if computer.network.Summary() == homeNetwork.Summary() {
				return networksAtHome
			}
			return nil
		}
		computer.after(2500*time.Millisecond, func() {
			computer.network = officeNetwork
			delete(computer.roundTripTimes, routerAddress)
		})
		computer.after(9500*time.Millisecond, func() {
			computer.sendErrors[routerAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(routerAddress)}, syscall.EHOSTUNREACH)
		})
		observations := computer.measure(t, planOf("ICMP", pingedHost("router at home", routerAddress), pingedHost("internet", firstAddress)), 14500*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "router at home", 0), map[string]int{
			"answered": 3, "discarded network_changed": 2, "lost no_answer": 10,
		})
	})
}

// The reply to a ping from the previous network arrives after the change. It does not prove that the current
// network permits the packets.
func TestALateAnswerDoesNotCountForAnotherNetwork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes[firstAddress] = 1200 * time.Millisecond
		computer.after(4500*time.Millisecond, func() { computer.network = officeNetwork })
		computer.after(5500*time.Millisecond, func() {
			computer.sendErrors[firstAddress] = sendError(&net.UDPAddr{IP: net.ParseIP(firstAddress)}, syscall.EHOSTUNREACH)
		})
		pings := pingsTo(computer.measure(t, planOf("ICMP", pingedHost("a", firstAddress)), 9500*time.Millisecond), "a", 0)
		requireOutcomes(t, pings, map[string]int{
			"answered": 4, "discarded network_changed": 2, "discarded blocked": 4,
		})
	})
}
