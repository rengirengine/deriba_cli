package probe

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

// These tests use a simulated computer. The tests of the probe types use the loopback interface.

// requestTo returns a request with one ping per second.
func requestTo(probeType string, pingCount int, hosts ...string) MeasurementRequest {
	request := MeasurementRequest{ProbeType: probeType, PingCount: pingCount, Interval: time.Second}
	for _, host := range hosts {
		request.Targets = append(request.Targets, Target{Identifier: host, Host: host})
	}
	return request
}

func (computer *memoryComputer) samplingOf(t *testing.T, request MeasurementRequest) *Sampling {
	t.Helper()
	plan, err := request.plan()
	if err != nil {
		t.Fatal(err)
	}
	return computer.newSampling(t, plan)
}

// measureRequest calls measureWith on the simulated computer.
func (computer *memoryComputer) measureRequest(ctx context.Context, t *testing.T, request MeasurementRequest) Measurement {
	t.Helper()
	measurement := measureWith(ctx, computer.samplingOf(t, request), request)
	requireConsistentMeasurement(t, request, measurement)
	return measurement
}

// requireConsistentMeasurement checks the conditions that apply to every measurement.
func requireConsistentMeasurement(t *testing.T, request MeasurementRequest, measurement Measurement) {
	t.Helper()
	if len(measurement.Targets) != len(request.Targets) {
		t.Fatalf("%d results for %d targets", len(measurement.Targets), len(request.Targets))
	}
	for targetIndex, target := range measurement.Targets {
		identifier := request.Targets[targetIndex].Identifier
		if len(target.Pings) > request.PingCount {
			t.Errorf("%s has %d pings, want up to %d", identifier, len(target.Pings), request.PingCount)
		}
		for _, ping := range target.Pings {
			if ping.TargetIdentifier != identifier {
				t.Errorf("a ping to %s belongs to %s", ping.TargetIdentifier, identifier)
			}
		}
		hasRoute := len(target.Routers) > 0 || target.DestinationHopNumber != 0
		if hasRoute && !target.IsRouteMeasured {
			t.Errorf("%s has a route that was not measured", identifier)
		}
		previousHopNumber := 0
		for _, router := range target.Routers {
			if router.HopNumber <= previousHopNumber || len(router.Pings) > request.PingCount {
				t.Errorf("%s has router %d with %d pings after router %d, want routers in ascending order with up to %d pings",
					identifier, router.HopNumber, len(router.Pings), previousHopNumber, request.PingCount)
			}
			previousHopNumber = router.HopNumber
		}
	}
}

// requirePings compares pings with want, which contains the round-trip time in milliseconds of each ping or
// its outcome if there was no response.
func requirePings(t *testing.T, name string, pings []sampler.Ping, want string) {
	t.Helper()
	var results []string
	for _, ping := range pings {
		if ping.Outcome == sampler.OutcomeAnswered {
			results = append(results, fmt.Sprint(math.Round(ping.RoundTripTime.Seconds()*1000)))
		} else {
			results = append(results, string(ping.Outcome))
		}
	}
	if got := strings.Join(results, " "); got != want {
		t.Errorf("%s: got the pings %q, want %q", name, got, want)
	}
}

func TestAMeasurement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.after(1500*time.Millisecond, func() { delete(computer.roundTripTimes, secondAddress) })
		computer.after(2500*time.Millisecond, func() { computer.roundTripTimes[secondAddress] = 30 * time.Millisecond })
		measurement := computer.measureRequest(context.Background(), t, requestTo("ICMP", 4, firstAddress, secondAddress, silentAddress))
		// The last ping is sent after three seconds and has a timeout of 1.5 seconds. The description of the
		// network at the start and at the end adds networkDelay twice.
		wantDuration := 4500*time.Millisecond + 2*computer.networkDelay
		if duration := time.Since(computer.startedAt); duration != wantDuration {
			t.Errorf("the measurement took %v, want %v", duration, wantDuration)
		}
		requirePings(t, "the first target", measurement.Targets[0].Pings, "20 20 20 20")
		requirePings(t, "the second target", measurement.Targets[1].Pings, "20 20 lost 30")
		requirePings(t, "the silent target", measurement.Targets[2].Pings, "lost lost lost lost")
		for index, target := range measurement.Targets {
			if target.IsRouteMeasured {
				t.Errorf("target %d has a route", index)
			}
		}
		if want := []string{"Deriba sent the ICMPv4 echo requests to the targets through the socket in memory."}; !slices.Equal(measurement.Notes, want) {
			t.Errorf("notes %q, want %q", measurement.Notes, want)
		}
	})
}

// A canceled measurement does not wait for the pending responses. These pings are discarded and do not count
// as lost.
func TestACanceledMeasurement(t *testing.T) {
	wantPings := map[string][]string{
		"ICMP": {"20 20 20 discarded", "lost lost discarded discarded"},
		// Traceroute pings each of its two targets every two seconds.
		"Traceroute": {"20 20", "lost discarded"},
	}
	for probeType, want := range wantPings {
		synctest.Test(t, func(t *testing.T) {
			computer := newMemoryComputer(t)
			computer.routerCount = 2
			ctx, cancel := context.WithTimeout(context.Background(), 3010*time.Millisecond)
			defer cancel()
			measurement := computer.measureRequest(ctx, t, requestTo(probeType, 10, firstAddress, silentAddress))
			for index, target := range measurement.Targets {
				requirePings(t, fmt.Sprintf("%s to target %d", probeType, index+1), target.Pings, want[index])
			}
		})
	}
}

// During the measurement, the computer sleeps or its clock is set back. The measurement must continue and
// report the interruption in a note. The ping that was pending does not count.
func TestAnInterruptedMeasurement(t *testing.T) {
	for sleptFor, wantDuration := range map[time.Duration]string{
		90 * time.Second: "about 1.5 minutes",
		-2 * time.Second: "about 2 seconds",
	} {
		synctest.Test(t, func(t *testing.T) {
			computer := newMemoryComputer(t)
			computer.after(1010*time.Millisecond, func() { computer.sleptFor = sleptFor })
			measurement := computer.measureRequest(context.Background(), t, requestTo("ICMP", 5, firstAddress))
			requirePings(t, "the target", measurement.Targets[0].Pings, "20 discarded 20 20 20")
			want := "Deriba does not count the pings of " + wantDuration + ", because the computer was asleep, its clock was set back or the command was suspended."
			if notes := strings.Join(measurement.Notes, "\n"); !strings.Contains(notes, want) {
				t.Errorf("the notes %q do not contain %q", measurement.Notes, want)
			}
		})
	}
}

func TestAMeasurementSumsItsInterruptions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.after(1010*time.Millisecond, func() { computer.sleptFor = 90 * time.Second })
		computer.after(3010*time.Millisecond, func() { computer.sleptFor = 120 * time.Second })
		measurement := computer.measureRequest(context.Background(), t, requestTo("ICMP", 5, firstAddress))
		if notes := strings.Join(measurement.Notes, "\n"); !strings.Contains(notes, "Deriba does not count the pings of about 2 minutes, ") {
			t.Errorf("the notes %q do not contain the sum of 90 s and 30 s", measurement.Notes)
		}
	})
}

// The user stops the process with Control-Z while it sends the first ping and continues it later. This ping
// does not count.
func TestAMeasurementOfAStoppedProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		request := requestTo("ICMP", 5, firstAddress)
		sampling := computer.samplingOf(t, request)
		openSocket := sampling.openSocket
		sampling.openSocket = func(options icmp.ListenOptions) (echoSocket, error) {
			// The loop of the sampling opens the socket for the first ping.
			computer.stopProcess(time.Minute)
			return openSocket(options)
		}
		measurement := measureWith(context.Background(), sampling, request)
		requirePings(t, "the target", measurement.Targets[0].Pings, "discarded 20 20 20 20")
		if notes := strings.Join(measurement.Notes, "\n"); !strings.Contains(notes, "Deriba does not count the pings of about 1 minute, ") {
			t.Errorf("the notes %q do not describe the interruption of one minute", measurement.Notes)
		}
	})
}

func TestTheNoteAboutAnInterruptionRecommendsHowToKeepTheComputerAwake(t *testing.T) {
	for operatingSystem, wantCommand := range map[string]string{
		"darwin": "`caffeinate -i deriba ping ...`",
		"linux":  "`systemd-inhibit deriba ping ...`",
	} {
		if hint := keepAwakeHint(operatingSystem); !strings.Contains(hint, wantCommand) {
			t.Errorf("%s: the hint %q does not name %s", operatingSystem, hint, wantCommand)
		}
	}
}

// All lookups of a measurement share one networkFacts, which stores the results. The result of a canceled
// lookup, for example after a sleep, must not be stored.
func TestTheNetworkForgetsCanceledLookups(t *testing.T) {
	network := fakeNetwork(false, true, "", nil)
	lookupCount := 0
	network.lookupAddresses = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		lookupCount++
		return []net.IPAddr{{IP: net.ParseIP(firstAddress)}}, ctx.Err()
	}
	discoveryCount := 0
	network.findNAT64Prefix = func(ctx context.Context) (netip.Prefix, error) {
		discoveryCount++
		return netip.MustParsePrefix("64:ff9b::/96"), ctx.Err()
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for index, ctx := range []context.Context{canceled, context.Background(), context.Background()} {
		_, lookupError := network.lookupHostAddresses(ctx, "www.example.com")
		_, prefixError := network.nat64Prefix(ctx)
		wantError := index == 0
		if (lookupError != nil) != wantError || (prefixError != nil) != wantError {
			t.Errorf("call %d: the errors are %v and %v, want errors: %v", index+1, lookupError, prefixError, wantError)
		}
	}
	if lookupCount != 2 || discoveryCount != 2 {
		t.Errorf("%d lookups and %d discoveries, want the canceled one and one more of each", lookupCount, discoveryCount)
	}
}

// Linux can deny a user all ICMP sockets, and a configured source address may not exist. The measurement must
// report these errors immediately.
func TestAMeasurementEndsWhenItsSocketsCannotBeOpened(t *testing.T) {
	for _, probeType := range []string{"ICMP", "Traceroute"} {
		for _, openError := range []error{syscall.EPERM, syscall.EADDRNOTAVAIL} {
			synctest.Test(t, func(t *testing.T) {
				computer := newMemoryComputer(t)
				computer.openError = func(icmp.ListenOptions) error { return openError }
				measurement := computer.measureRequest(context.Background(), t, requestTo(probeType, 3, firstAddress, "missing.example", secondAddress))
				if duration := time.Since(computer.startedAt); duration > 100*time.Millisecond {
					t.Errorf("%s: the measurement without a socket took %v", probeType, duration)
				}
				for _, target := range measurement.Targets {
					ping := target.Pings[0]
					hasSocketError := ping.Message == openError.Error()
					hasAddress := ping.Address != ""
					hasLeft := ping.Outcome == sampler.OutcomeAnswered || ping.Outcome == sampler.OutcomeLost
					if hasLeft || hasSocketError != hasAddress || ping.Message == "" || target.IsRouteMeasured {
						t.Errorf("%s: got %+v, want the error of the socket or of the lookup", probeType, target)
					}
				}
			})
		}
	}
}

// The computer does not support IPv6. The address of the second target is still unknown when the socket for
// the first target fails.
func TestAMeasurementPingsTheTargetsWhoseSocketWorks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.hosts["www.example.com"] = []string{firstAddress}
		computer.lookupDelay = time.Second
		computer.openError = func(options icmp.ListenOptions) error {
			if options.IPVersion == 6 {
				return syscall.EAFNOSUPPORT
			}
			return nil
		}
		request := requestTo("Traceroute", 3, "2001:db8::1", "www.example.com")
		request.ProbeSettings = Settings{"ipversion": "auto"}
		targets := computer.measureRequest(context.Background(), t, request).Targets
		requirePings(t, "the target over IPv6", targets[0].Pings, "discarded discarded discarded")
		if targets[0].Pings[0].Message != syscall.EAFNOSUPPORT.Error() || targets[0].IsRouteMeasured {
			t.Errorf("got %+v, want the error of the socket", targets[0])
		}
		requirePings(t, "the target over IPv4", targets[1].Pings, "20 20 20")
		if !targets[1].IsRouteMeasured {
			t.Errorf("got %+v, want a route", targets[1])
		}
	})
}

// The first page redirects to a server whose name temporarily cannot be resolved.
func TestAMeasurementCountsThePingsThatDoNotFindTheirServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		request := requestTo("Curl", 4, firstAddress, "missing.example")
		sampling := computer.samplingOf(t, request)
		checkCount := 0
		sampling.targets[firstAddress].check = func(context.Context, net.IPAddr, *networkFacts) (time.Duration, string, error) {
			checkCount++
			if checkCount == 2 {
				return 0, "", &net.DNSError{Err: "no such host", Name: "www.example.com", IsNotFound: true}
			}
			return 20 * time.Millisecond, "", nil
		}
		targets := measureWith(context.Background(), sampling, request).Targets
		requirePings(t, "the page", targets[0].Pings, "20 not_sent 20 20")
		requirePings(t, "the missing host", targets[1].Pings, "not_sent not_sent not_sent not_sent")
	})
}

// The computer cannot look up its gateway after a sleep. The measurement must continue with the address that
// it already has.
func TestAMeasurementKeepsTheAddressOfItsTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		lookupCount := 0
		useGateways(t, func(int) (net.IPAddr, error) {
			lookupCount++
			if lookupCount > 1 {
				return net.IPAddr{}, errors.New("the routing table is empty")
			}
			return net.IPAddr{IP: net.ParseIP(routerAddress)}, nil
		})
		computer.after(1500*time.Millisecond, func() { computer.sleptFor = time.Hour })
		target := computer.measureRequest(context.Background(), t, requestTo("ICMP", 4, GatewayHost)).Targets[0]
		requirePings(t, "the gateway", target.Pings, "20 20 20 20")
		if lastAddress := target.Pings[3].Address; lastAddress != routerAddress || lookupCount != 2 {
			t.Errorf("the last ping went to %q after %d lookups, want %s after 2 lookups", lastAddress, lookupCount, routerAddress)
		}
	})
}

// The ICMP probe of `deriba ping` uses ipversion = auto. On a network with IPv4, a note about the IP version
// is not necessary.
func TestAMeasurementOverIPv4DoesNotExplainItsIPVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		request := requestTo("ICMP", 1, firstAddress)
		request.ProbeSettings = Settings{"ipversion": "auto"}
		measurement := computer.measureRequest(context.Background(), t, request)
		if want := []string{"Deriba sent the ICMPv4 echo requests to the targets through the socket in memory."}; !slices.Equal(measurement.Notes, want) {
			t.Errorf("notes %q, want %q", measurement.Notes, want)
		}
	})
}

// The defaults in TypeDescription must match the values that readTarget uses. The checks do not send
// anything, because their context has ended, but their errors contain the server.
func TestTheDocumentedDefaultsApply(t *testing.T) {
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	describe := func(target *samplingTarget) string {
		description := fmt.Sprintf("a timeout of %v", target.timeout)
		if target.echo != nil {
			return fmt.Sprintf("%s for the echo requests %+v", description, *target.echo)
		}
		_, _, err := target.check(ended, addressFromText(firstAddress), fakeNetwork(true, false, "", nil))
		return fmt.Sprintf("%s for the check that ends with %q", description, err)
	}
	for _, typeName := range TypeNames() {
		selectedType := probeTypesByName[typeName]
		documentedSettings := Settings{}
		for _, setting := range selectedType.description.Settings {
			documentedSettings[setting.Name] = setting.DefaultValue
		}
		target, err := selectedType.readTarget(nil, firstAddress)
		if err != nil {
			t.Fatal(err)
		}
		documentedTarget, err := selectedType.readTarget(documentedSettings, firstAddress)
		if err != nil {
			t.Fatal(err)
		}
		got := describe(target)
		if want := describe(documentedTarget); got != want {
			t.Errorf("%s without settings has %s, want %s", typeName, got, want)
		}
		if target.check != nil && !strings.Contains(got, firstAddress) {
			t.Errorf("%s: %s, want an error that names the server", typeName, got)
		}
	}
}

func TestTheSocketOfAMeasurementHasTheSettingsOfTheProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		request := requestTo("ICMP", 1, firstAddress)
		request.ProbeSettings = Settings{"tos": "184", "socket": "raw", "sourceaddress": "192.0.2.10"}
		computer.measureRequest(context.Background(), t, request)
		if len(computer.sockets) != 1 {
			t.Fatalf("opened %d sockets, want 1", len(computer.sockets))
		}
		want := icmp.ListenOptions{
			IPVersion:     4,
			SocketKind:    icmp.SocketKindRaw,
			TypeOfService: 184,
			SourceAddress: "192.0.2.10",
		}
		if got := computer.sockets[0].options; got != want {
			t.Errorf("opened a socket with %+v, want %+v", got, want)
		}
	})
}

// The measurements do not have targets, so they end immediately.
func TestTheLargestMeasurement(t *testing.T) {
	for pingCount, isValid := range map[int]bool{0: false, 1: true, MaximumPingCount: true, MaximumPingCount + 1: false} {
		_, err := Measure(context.Background(), requestTo("ICMP", pingCount))
		if (err == nil) != isValid {
			t.Errorf("%d pings per target: got the error %v, want an error: %v", pingCount, err, !isValid)
		}
	}
}

func TestAMeasurementNeedsAnInterval(t *testing.T) {
	request := requestTo("ICMP", 1, firstAddress)
	request.Interval = 0
	_, err := Measure(context.Background(), request)
	if err == nil {
		t.Error("a measurement without a time between its pings is valid")
	}
}

func TestTheNotesNameAChangeOfTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.after(1500*time.Millisecond, func() { computer.network = officeNetwork })
		measurement := computer.measureRequest(context.Background(), t, requestTo("ICMP", 3, firstAddress))
		want := "The results belong to two internet connections, which were IPv4 through en0 from 192.168.1.23 at the start " +
			"and IPv4 through en0 from 10.20.0.7 at the end of the measurement."
		if !slices.Contains(measurement.Notes, want) {
			t.Errorf("notes %q, want %q", measurement.Notes, want)
		}
	})
}

// Packets to this computer itself do not use the internet connection.
func TestTheConnectionDoesNotMatterForThisComputerAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.roundTripTimes["127.0.0.1"] = time.Millisecond
		computer.after(1500*time.Millisecond, func() { computer.network = officeNetwork })
		measurement := computer.measureRequest(context.Background(), t, requestTo("ICMP", 3, "127.0.0.1"))
		requirePings(t, "this computer", measurement.Targets[0].Pings, "1 1 1")
		if len(measurement.Notes) != 1 {
			t.Errorf("notes %q, want the one about the socket alone", measurement.Notes)
		}
	})
}
