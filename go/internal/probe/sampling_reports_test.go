package probe

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/sampler"
)

// The recorder stores the details of the network together with each change.
func TestAReportContainsTheDetailsOfANewNetwork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.after(7*time.Second, func() { computer.network = officeNetwork })
		ctx, cancel := context.WithTimeout(context.Background(), 14500*time.Millisecond)
		defer cancel()
		var networks []string
		computer.newSampling(t, planOf("ICMP", pingedHost("a", firstAddress))).Run(ctx, func(report SamplingReport) {
			changes := observationsOf[sampler.NetworkChange](report.Observations)
			if len(changes) == 0 {
				if report.Network != nil {
					t.Errorf("a report without a change has the network %s", report.Network.Summary())
				}
				return
			}
			networks = append(networks, report.Network.Summary())
			if changes[0].Network != coreNetwork(*report.Network) {
				t.Errorf("the change to %v has the details of %s", changes[0].Network, report.Network.Summary())
			}
		})
		if len(networks) != 2 || networks[0] != homeNetwork.Summary() || networks[1] != officeNetwork.Summary() {
			t.Errorf("the reports have the networks %q", networks)
		}
	})
}

// A changed configuration starts a new sampling. Targets that already have an address must not wait for a
// lookup, which can fail.
func TestASamplingContinuesWithTheKnownAddresses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		computer := newMemoryComputer(t)
		computer.hosts["a.example"] = []string{firstAddress}
		target := pingedHost("a", "a.example")
		sampling := computer.newSampling(t, planOf("ICMP", target, pingedHost("missing", "missing.example")))
		observe(sampling, 2500*time.Millisecond)
		addresses := sampling.KnownAddresses()
		if len(addresses) != 1 || addresses["a"] != firstAddress {
			t.Fatalf("known addresses %v, want %s for a", addresses, firstAddress)
		}

		delete(computer.hosts, "a.example")
		target.KnownAddress = addresses["a"]
		observations := computer.measure(t, planOf("ICMP", target), 2400*time.Millisecond)
		requireOutcomes(t, pingsTo(observations, "a", 0), map[string]int{"answered": 3})
	})
}
