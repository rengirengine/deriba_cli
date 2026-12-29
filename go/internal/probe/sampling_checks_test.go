package probe

import (
	"context"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/sampler"
)

// The name of a large website has several addresses, whose order changes.
func TestAHostKeepsItsAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.hosts["www.example.com"] = []string{firstAddress, secondAddress}
		computer.after(time.Minute, func() { computer.hosts["www.example.com"] = []string{secondAddress, firstAddress} })
		computer.after(6*time.Minute, func() { computer.hosts["www.example.com"] = []string{secondAddress} })
		target := pingedHost("a", "www.example.com")
		target.Pace = sampler.FixedPace(time.Minute)
		var addresses []string
		for _, ping := range pingsTo(computer.measure(t, planOf("ICMP", target), 12*time.Minute+30*time.Second), "a", 0) {
			addresses = append(addresses, ping.Address)
		}
		// The sampler looks up the address again after 5 and 10 minutes. The ping that is due at the same time is
		// still sent to the previous address.
		want := append(slices.Repeat([]string{firstAddress}, 11), secondAddress, secondAddress)
		if !slices.Equal(addresses, want) {
			t.Errorf("the pings went to %v, want %v", addresses, want)
		}
	})
}

// The network changes while a slow lookup is in progress. The lookup in the new network ends first, so the
// result of the slow lookup must be ignored. The next lookup must also keep the address in use instead of
// that result.
func TestAnOutdatedLookupDoesNotChangeTheAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.hosts["www.example.com"] = []string{firstAddress, secondAddress}
		computer.after(4*time.Minute, func() { computer.hosts["www.example.com"] = []string{secondAddress} })
		computer.after(301*time.Second, func() {
			computer.hosts["www.example.com"] = []string{secondAddress, firstAddress}
			computer.network = officeNetwork
		})
		target := pingedHost("a", "www.example.com")
		target.Pace = sampler.FixedPace(time.Minute)
		sampling := computer.newSampling(t, planOf("ICMP", target))
		var lookupCount atomic.Int64
		sampling.newNetwork = func() *networkFacts {
			network := computer.newNetwork()
			lookupAddresses := network.lookupAddresses
			network.lookupAddresses = func(ctx context.Context, host string) ([]net.IPAddr, error) {
				addresses, err := lookupAddresses(ctx, host)
				// The second lookup starts after five minutes.
				if lookupCount.Add(1) == 2 {
					time.Sleep(10 * time.Second)
				}
				return addresses, err
			}
			return network
		}
		for _, ping := range pingsTo(observe(sampling, 11*time.Minute+30*time.Second), "a", 0) {
			if ping.Address != firstAddress {
				t.Errorf("the ping at %v went to %s, want %s", ping.SentAt, ping.Address, firstAddress)
			}
		}
	})
}

// hangingWork counts lookups or checks that end only when their context is canceled.
type hangingWork struct {
	started int
	running int
}

// wait blocks until ctx ends and returns its error. The mutex protects the counters. The sleep at the start
// gives the previous goroutine time to end.
func (work *hangingWork) wait(ctx context.Context, t *testing.T, mutex *sync.Mutex) error {
	time.Sleep(time.Millisecond)
	mutex.Lock()
	work.started++
	work.running++
	if work.running > 1 {
		t.Error("the work before this one is still in progress")
	}
	mutex.Unlock()
	<-ctx.Done()
	mutex.Lock()
	work.running--
	mutex.Unlock()
	return ctx.Err()
}

// The sampler detects the sleep at the next network check, after five seconds. It must then cancel the check
// and the lookup in progress and start new ones.
func TestASleepEndsTheWorkInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.after(1500*time.Millisecond, func() { computer.sleptFor = time.Hour })
		page := pingedHost("page", firstAddress)
		page.Settings = Settings{"timeout": "10"}
		plan := planOf("TCPPing", page)
		plan.Probes = append(plan.Probes, SampledProbe{ProbeType: "ICMP", Targets: []SampledTarget{pingedHost("host", "www.example.com")}})
		sampling := computer.newSampling(t, plan)
		var mutex sync.Mutex
		var checks, lookups hangingWork
		sampling.targets["page"].check = func(ctx context.Context, _ net.IPAddr, _ *networkFacts) (time.Duration, string, error) {
			return 0, "", checks.wait(ctx, t, &mutex)
		}
		sampling.newNetwork = func() *networkFacts {
			network := computer.newNetwork()
			network.lookupAddresses = func(ctx context.Context, host string) ([]net.IPAddr, error) {
				return nil, lookups.wait(ctx, t, &mutex)
			}
			return network
		}
		observe(sampling, 8*time.Second)
		if checks.started != 2 || lookups.started != 2 {
			t.Errorf("%d checks and %d lookups were started, want 2 of each", checks.started, lookups.started)
		}
	})
}

func TestAHostWithoutAnAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.after(5*time.Second, func() { computer.hosts["new.example.com"] = []string{firstAddress} })
		pings := pingsTo(computer.measure(t, planOf("ICMP", pingedHost("a", "new.example.com")), 14500*time.Millisecond), "a", 0)
		// The second lookup starts after 10 seconds, together with the last ping that fails.
		requireOutcomes(t, pings, map[string]int{"not_sent no_address": 11, "answered": 4})
		if want := `cannot find the IP address of "new.example.com": lookup new.example.com: no such host`; pings[0].Message != want {
			t.Errorf("the message of the ping is %q, want %q", pings[0].Message, want)
		}
	})
}

func TestAtMostTwentyLookupsRunAtTheSameTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		var targets []SampledTarget
		for index := range 50 {
			target := pingedHost("target "+strconv.Itoa(index), firstAddress)
			target.PingCount = 1
			targets = append(targets, target)
		}
		sampling := computer.newSampling(t, planOf("ICMP", targets...))
		var mutex sync.Mutex
		runningLookups := 0
		mostLookups := 0
		sampling.newNetwork = func() *networkFacts {
			mutex.Lock()
			runningLookups++
			mostLookups = max(mostLookups, runningLookups)
			mutex.Unlock()
			time.Sleep(time.Second)
			mutex.Lock()
			runningLookups--
			mutex.Unlock()
			return computer.newNetwork()
		}
		pings := observationsOf[sampler.Ping](observe(sampling, time.Minute))
		if len(pings) != 50 || mostLookups != 20 {
			t.Errorf("got %d pings and %d lookups at the same time, want 50 and 20", len(pings), mostLookups)
		}
	})
}

// newCheckSampling returns a sampling with one target that is measured with check. The timeout is 5 seconds.
func (computer *memoryComputer) newCheckSampling(t *testing.T, check checkFunction) *Sampling {
	t.Helper()
	target := pingedHost("a", firstAddress)
	target.Pace = sampler.FixedPace(10 * time.Second)
	sampling := computer.newSampling(t, planOf("TCPPing", target))
	sampling.targets["a"].check = check
	return sampling
}

func TestACheckEndsAtItsTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		sampling := computer.newCheckSampling(t, func(ctx context.Context, _ net.IPAddr, _ *networkFacts) (time.Duration, string, error) {
			<-ctx.Done()
			return 0, "", ctx.Err()
		})
		pings := pingsTo(observe(sampling, 28*time.Second), "a", 0)
		requireOutcomes(t, pings, map[string]int{"lost no_answer": 3})
		if pings[0].Address != firstAddress || pings[0].Message != context.DeadlineExceeded.Error() {
			t.Errorf("the check of %s has the message %q", pings[0].Address, pings[0].Message)
		}
	})
}

// The sampling ends while a check is in progress. The check must not be canceled before the sampler has
// stopped, because it would count as lost.
func TestACheckAtTheEndOfTheSampling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		var hasStarted atomic.Bool
		sampling := computer.newCheckSampling(t, func(ctx context.Context, _ net.IPAddr, _ *networkFacts) (time.Duration, string, error) {
			hasStarted.Store(true)
			<-ctx.Done()
			return 0, "", ctx.Err()
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var observations []sampler.Observation
		sampling.Run(ctx, func(report SamplingReport) {
			observations = append(observations, report.Observations...)
			if hasStarted.Load() {
				cancel()
				// If cancel had also canceled the check, the check would report its error now.
				synctest.Wait()
			}
		})
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"discarded stopped": 1})
		if duration := time.Since(computer.startedAt); duration > time.Second {
			t.Errorf("the sampling waited %v for the check", duration)
		}
	})
}

// After a successful check, EHOSTUNREACH no longer means that macOS rejects the packets (see
// TestAnUnreachableHostOnMacOS).
func TestAnUnreachableServerOnMacOS(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		unreachable := &net.OpError{
			Op:   "dial",
			Net:  "tcp",
			Addr: &net.TCPAddr{IP: net.ParseIP(firstAddress), Port: 80},
			Err:  syscall.EHOSTUNREACH,
		}
		results := make(chan error, 3)
		results <- unreachable
		results <- nil
		results <- unreachable
		sampling := computer.newCheckSampling(t, func(ctx context.Context, _ net.IPAddr, _ *networkFacts) (time.Duration, string, error) {
			return time.Millisecond, "", <-results
		})
		pings := pingsTo(observe(sampling, 25*time.Second), "a", 0)
		requireOutcomes(t, pings, map[string]int{"discarded blocked": 1, "answered": 1, "lost no_answer": 1})
	})
}

// The process is stopped when the timeout of a check ends. The response may have arrived in the meantime, so
// the check must not count as lost.
func TestACheckWhileTheProcessWasStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		sampling := computer.newCheckSampling(t, func(ctx context.Context, _ net.IPAddr, _ *networkFacts) (time.Duration, string, error) {
			time.Sleep(8 * time.Second)
			return 0, "", ctx.Err()
		})
		requireOutcomes(t, pingsTo(observe(sampling, 9*time.Second), "a", 0), map[string]int{"discarded slept": 1})
	})
}

func TestTheAddressOfATarget(t *testing.T) {
	withIPv4 := fakeNetwork(true, false, "", nil)
	withIPv6Alone := fakeNetwork(false, true, "64:ff9b::/96", nil)
	followsNetwork := Settings{"ipversion": "auto"}
	cases := []struct {
		probeType string
		settings  Settings
		network   *networkFacts
		host      string
		want      string
	}{
		{"ICMP", nil, withIPv4, "192.0.2.33", "192.0.2.33"},
		{"ICMP", nil, withIPv6Alone, "192.0.2.33", "192.0.2.33"},
		{"ICMP", nil, withIPv4, "2001:db8::1", ""},
		{"ICMP", followsNetwork, withIPv4, "192.0.2.33", "192.0.2.33"},
		{"ICMP", followsNetwork, withIPv6Alone, "192.0.2.33", "64:ff9b::c000:221"},
		{"Traceroute", followsNetwork, withIPv6Alone, "192.0.2.33", "64:ff9b::c000:221"},
		{"ICMPv6", nil, withIPv4, "2001:db8::1", "2001:db8::1"},
		{"ICMPv6", nil, withIPv4, "fe80::1%en0", "fe80::1%en0"},
		{"Traceroute6", nil, withIPv6Alone, "192.0.2.33", "64:ff9b::c000:221"},
		{"TCPPing", nil, withIPv4, "192.0.2.33", "192.0.2.33"},
		{"TCPPing", nil, withIPv4, "2001:db8::1", "2001:db8::1"},
		{"TCPPing", nil, withIPv6Alone, "192.0.2.33", "64:ff9b::c000:221"},
		{"DNS", Settings{"server": "192.0.2.53"}, withIPv4, "192.0.2.33", "192.0.2.53"},
		{"Curl", Settings{"urlformat": "https://192.0.2.80:8443/%host%"}, withIPv4, "192.0.2.33", "192.0.2.80"},
	}
	for _, testCase := range cases {
		target, err := probeTypesByName[testCase.probeType].readTarget(testCase.settings, testCase.host)
		if err != nil {
			t.Fatal(err)
		}
		address, err := target.lookUp(context.Background(), testCase.network)
		got := ""
		if err == nil {
			got = textOfAddress(address)
		}
		if got != testCase.want {
			t.Errorf("%s with the settings %v looks up %s as %q (%v), want %q",
				testCase.probeType, testCase.settings, testCase.host, got, err, testCase.want)
		}
	}
}

func TestTheServerOfAWebPage(t *testing.T) {
	for host, want := range map[string]string{
		"www.example.com":      "www.example.com",
		"www.example.com:8443": "www.example.com",
		"2001:db8::1":          "2001:db8::1",
		"fe80::1%en0":          "fe80::1%en0",
		GatewayHost:            GatewayHost,
		"not a host":           "not a host",
	} {
		target, err := probeTypesByName["Curl"].readTarget(nil, host)
		if err != nil {
			t.Fatal(err)
		}
		if target.lookupHost != want {
			t.Errorf("the web page of %q is on the server %q, want %q", host, target.lookupHost, want)
		}
	}
}

// The address in use is kept even if the host lists another one first, but only within the same IP version.
func TestTheAddressInUseIsKept(t *testing.T) {
	addresses := []net.IPAddr{{IP: net.ParseIP("192.0.2.1")}, {IP: net.ParseIP("192.0.2.2")}, {IP: net.ParseIP("2001:db8::3")}}
	network := &networkFacts{names: map[string]nameLookup{"www.example.com": {addresses: addresses}}}
	for addressInUse, want := range map[string]string{
		"":            "192.0.2.1",
		"192.0.2.1":   "192.0.2.1",
		"192.0.2.2":   "192.0.2.2",
		"2001:db8::3": "192.0.2.1",
		"192.0.2.9":   "192.0.2.1",
	} {
		got := network.keepAddressInUse("www.example.com", addresses[0], addressInUse)
		if textOfAddress(got) != want {
			t.Errorf("with %q in use: got %s, want %s", addressInUse, textOfAddress(got), want)
		}
	}
	// The host of a target can also be an IP address.
	got := network.keepAddressInUse("192.0.2.1", addresses[0], "192.0.2.2")
	if textOfAddress(got) != "192.0.2.1" {
		t.Errorf("got %s for the host 192.0.2.1", textOfAddress(got))
	}
}
