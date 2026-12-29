package probe

// Address lookups and checks run in separate goroutines, because they take longer than a turn of the loop.
// Checks are the connections and queries of the probe types TCPPing, DNS and Curl.

import (
	"context"
	"net"
	"net/netip"
	"time"

	"deriba/internal/sampler"
)

// longestCheckDelay is the maximum time by which a check can exceed its timeout. A check that exceeds it
// indicates that the process was stopped during the timeout. The limit is high so that losses on a busy
// computer still count.
const longestCheckDelay = 500 * time.Millisecond

// wrongAnswerError is the error of a check whose server responded, but not as the settings of the target
// require.
type wrongAnswerError struct {
	message string
}

func (wrongAnswer *wrongAnswerError) Error() string {
	return wrongAnswer.message
}

const timeoutMeaning = "Number of seconds after which Deriba counts a ping without a response as lost."

func checkTimeoutDescription(defaultTimeoutSeconds string) SettingDescription {
	return SettingDescription{
		Name:             "timeout",
		SettableOnTarget: true,
		DefaultValue:     defaultTimeoutSeconds,
		Unit:             "seconds",
		Meaning:          timeoutMeaning,
	}
}

// runningWork contains the functions that cancel the lookups or the checks in progress, by target identifier.
// After a sleep or a network change, the sampler requests new work immediately and ignores the result of the
// previous work.
type runningWork map[string]context.CancelFunc

// replace cancels the work in progress for the target and returns the context for the new work.
func (running runningWork) replace(lifetime context.Context, targetIdentifier string) context.Context {
	endEarlierWork, isRunning := running[targetIdentifier]
	if isRunning {
		endEarlierWork()
	}
	ctx, cancel := context.WithCancel(lifetime)
	running[targetIdentifier] = cancel
	return ctx
}

// startLookup looks up the address of a target in a new goroutine. At most maximumParallelLookups run at the
// same time.
func (run *samplingRun) startLookup(lookup sampler.Lookup) {
	target := run.targets[lookup.TargetIdentifier]
	addressInUse := run.addressesInUse[lookup.TargetIdentifier]
	ctx := run.runningLookups.replace(run.lifetime, lookup.TargetIdentifier)
	run.workers.Go(func() {
		select {
		case run.lookupSlots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		network := run.newNetwork()
		address, err := target.lookUp(ctx, network)
		<-run.lookupSlots
		if err != nil {
			failure := sampler.Failure{Reason: sampler.ReasonNoAddress, Message: err.Error()}
			run.post(func(now sampler.Reading) {
				run.core.LookedUp(lookup, "", &failure, now)
			})
			return
		}
		address = network.keepAddressInUse(target.lookupHost, address, addressInUse)
		run.post(func(now sampler.Reading) {
			run.core.LookedUp(lookup, textOfAddress(address), nil, now)
		})
	})
}

// keepAddressInUse returns addressInUse if the host still has it, and found otherwise. The names of large
// websites have several addresses, whose order changes with each lookup. The result always has the IP version
// of found.
func (network *networkFacts) keepAddressInUse(host string, found net.IPAddr, addressInUse string) net.IPAddr {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	for _, address := range network.names[host].addresses {
		if textOfAddress(address) == addressInUse && ipVersionOf(address) == ipVersionOf(found) {
			return address
		}
	}
	return found
}

func ipVersionOf(address net.IPAddr) int {
	if address.IP.To4() != nil {
		return 4
	}
	return 6
}

// textOfAddress returns the format in which the sampler stores addresses.
func textOfAddress(address net.IPAddr) string {
	return netipAddress(address).String()
}

// addressFromText is the inverse of textOfAddress. It panics if the text is not a valid address.
func addressFromText(text string) net.IPAddr {
	address := netip.MustParseAddr(text)
	return net.IPAddr{IP: address.AsSlice(), Zone: address.Zone()}
}

// startCheck runs one check of the target in a new goroutine.
func (run *samplingRun) startCheck(request sampler.PingRequest, target *samplingTarget) {
	kind := run.kindOf(request.Address)
	answeredKinds := run.answeredKinds
	address := addressFromText(request.Address)
	network := run.newNetwork()
	ctx := run.runningChecks.replace(run.lifetime, request.TargetIdentifier)
	startedAt := run.readClock()
	run.recordSend(request, startedAt)
	run.workers.Go(func() {
		checkContext, cancel := context.WithTimeout(ctx, target.timeout)
		defer cancel()
		roundTripTime, serverAddress, err := target.check(checkContext, address, network)
		duration := run.readClock().Awake - startedAt.Awake
		run.post(func(now sampler.Reading) {
			result := sampler.CheckResult{RoundTripTime: roundTripTime, Address: serverAddress}
			switch {
			case duration > target.timeout+longestCheckDelay:
				// The process was stopped when the check should have ended, so the response may have arrived in the
				// meantime.
				result.Failure = &sampler.Failure{Reason: sampler.ReasonSlept}
			case err != nil:
				failure := checkFailure(run.operatingSystem, err, run.answeredKinds[kind])
				result.Failure = &failure
			default:
				answeredKinds[kind] = true
			}
			run.core.Checked(request.Number, result, now)
		})
	})
}
