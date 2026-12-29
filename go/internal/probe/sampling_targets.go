package probe

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"deriba/internal/sampler"
)

type samplingTarget struct {
	// lookupHost is the host whose address is looked up for the target.
	lookupHost string
	timeout    time.Duration
	// Either echo or check is set, depending on whether the target is measured with echo requests or with
	// checks.
	echo  *echoSettings
	check checkFunction
}

// checkFunction measures a target once, until ctx ends. address is the address of the lookupHost of the
// target. The function returns the round-trip time and the address of the server, which is empty if it equals
// the argument.
type checkFunction func(ctx context.Context, address net.IPAddr, network *networkFacts) (time.Duration, string, error)

// lookUp returns the address of the target in the current network. A probe with ipversion = auto accepts both
// IP versions, as TCPPing does (see lookupEitherVersion), so some of its targets can be measured over IPv4
// and others over IPv6. Other probes with echo requests require an address of their own IP version.
//
// With ipversion = auto, _gateway can have an IPv6 address although the computer has an IPv4 connection. This
// occurs with an IPv4 VPN on a network with the CLAT of macOS, where the probes cannot reach the IPv4 gateway
// (see ErrGatewayOfCLAT). The IPv6 gateway is the router of the network in this case.
func (target *samplingTarget) lookUp(ctx context.Context, network *networkFacts) (net.IPAddr, error) {
	hasFixedVersion := target.echo != nil && !target.echo.followsNetwork
	if hasFixedVersion {
		return network.resolveHost(ctx, target.lookupHost, target.echo.ipVersion)
	}
	return network.lookupEitherVersion(ctx, target.lookupHost)
}

func (sampling *Sampling) addProbe(probe SampledProbe) error {
	selectedType, err := lookupType(probe.ProbeType)
	if err != nil {
		return err
	}
	var targets []Target
	for _, target := range probe.Targets {
		targets = append(targets, target.Target)
	}
	settingsOfTargets, err := selectedType.readTargets(probe.ProbeSettings, targets)
	if err != nil {
		return err
	}
	for targetIndex, target := range probe.Targets {
		settings := settingsOfTargets[targetIndex]
		err = sampling.checkTarget(probe.ProbeType, target, settings)
		if err != nil {
			return err
		}
		sampling.addTarget(target, settings)
	}
	return nil
}

// checkTarget checks the parts of a target that are not settings. The paces must be above zero, because the
// sampler divides by them.
func (sampling *Sampling) checkTarget(probeType string, target SampledTarget, settings *samplingTarget) error {
	_, exists := sampling.targets[target.Identifier]
	measuresRoute := target.RoutePace != sampler.Pace{}
	switch {
	case target.Identifier == "":
		return fmt.Errorf("probe %s has a target with an empty identifier", probeType)
	case exists:
		return fmt.Errorf("target identifier %q appears twice in the plan", target.Identifier)
	case strings.TrimSpace(target.Host) == "":
		return fmt.Errorf("target %q does not have a host", target.Identifier)
	case !isAboveZero(target.Pace):
		return fmt.Errorf("the Pace of target %q must be above zero", target.Identifier)
	case measuresRoute && settings.echo == nil:
		return fmt.Errorf("target %q must not have a RoutePace, because the probe type %s does not send echo requests", target.Identifier, probeType)
	case measuresRoute && !isAboveZero(target.RoutePace):
		return fmt.Errorf("the RoutePace of target %q must be above zero", target.Identifier)
	case target.PingCount < 0:
		return fmt.Errorf("the PingCount of target %q must not be negative (it is %d)", target.Identifier, target.PingCount)
	}
	return nil
}

// checkRouteTurn requires a RouteTurn above zero if at least one route is measured. Otherwise, the plan can
// omit it.
func (sampling *Sampling) checkRouteTurn() error {
	measuresRoutes := slices.ContainsFunc(sampling.corePlan.Targets, func(target sampler.Target) bool {
		return target.RoutePace != sampler.Pace{}
	})
	isLeftOut := !measuresRoutes && sampling.corePlan.RouteTurn == sampler.Pace{}
	if !isLeftOut && !isAboveZero(sampling.corePlan.RouteTurn) {
		return errors.New("the RouteTurn of the plan must be above zero")
	}
	return nil
}

// isAboveZero checks both intervals of the pace.
func isAboveZero(pace sampler.Pace) bool {
	return pace.Normal > 0 && pace.Saving > 0
}

// addTarget adds a target that has already been checked.
func (sampling *Sampling) addTarget(target SampledTarget, settings *samplingTarget) {
	sampling.targets[target.Identifier] = settings
	coreTarget := sampler.Target{
		Identifier:   target.Identifier,
		KnownAddress: target.KnownAddress,
		IsCheck:      settings.check != nil,
		Pace:         target.Pace,
		Timeout:      settings.timeout,
		RoutePace:    target.RoutePace,
		PingCount:    target.PingCount,
	}
	if settings.echo != nil {
		coreTarget.MaximumHops = settings.echo.maximumHops
	}
	sampling.corePlan.Targets = append(sampling.corePlan.Targets, coreTarget)
	if target.PingCount == 0 {
		sampling.isLimited = false
	}
}
