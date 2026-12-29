package main

// This file reads the pings of the recorder for `deriba live --target`.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"deriba/internal/config"
	"deriba/internal/monitor"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/sampler"
	"deriba/internal/textfmt"
)

// recordedPingsPause is the time between two reads of the ping log.
const recordedPingsPause = 250 * time.Millisecond

// newRecordedPlan returns the plan for the pings of the recorder. If they cannot be read, it prints the
// problem and returns the exit status of the command.
func newRecordedPlan(invocation *invocation, options liveOptions, now time.Time) (livePlan, int) {
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return livePlan{}, printConfigurationError(invocation, err)
	}
	targets, err := findRecordedTargets(configuration, options.targetQueries)
	if err != nil {
		return livePlan{}, printFailure(invocation, "%v", err)
	}
	pings, err := openRecordedPings(configuration.General.DataDirectory, targets, now.Add(-options.lastSpan))
	if err != nil {
		return livePlan{}, printFailure(invocation, "%v", err)
	}
	earlier, err := pings.read()
	if err != nil {
		pings.close()
		return livePlan{}, printFailure(invocation, "%v", err)
	}
	plan := livePlan{
		heading:   pings.heading(),
		notes:     pings.notes(invocation),
		startedAt: pings.since,
		network:   pings.network,
		earlier:   earlier,
		run:       pings.run,
	}
	for _, target := range targets {
		plan.targets = append(plan.targets, target.plan)
	}
	return plan, exitSuccess
}

type recordedTarget struct {
	plan liveTargetPlan
	// document contains the settings of the target, as the recorder writes them to its log.
	document pinglog.TargetDocument
	// isMeasured is true while the recorder measures the target with the same host and settings as document.
	isMeasured bool
}

func findRecordedTargets(configuration *config.Configuration, queries []string) ([]*recordedTarget, error) {
	documents := monitor.NewPlan(configuration).Targets
	var targets []*recordedTarget
	for _, query := range queries {
		target, err := configuration.FindTarget(query)
		if err != nil {
			return nil, err
		}
		err = checkTargetIsMeasured(target)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(targets, func(earlier *recordedTarget) bool { return earlier.plan.identifier == target.Identifier }) {
			return nil, fmt.Errorf("the target %s appears twice. Remove one of the two --target options", target.Identifier)
		}
		index := slices.IndexFunc(documents, func(document pinglog.TargetDocument) bool {
			return document.TargetIdentifier == target.Identifier
		})
		targets = append(targets, &recordedTarget{
			plan: liveTargetPlan{
				identifier:    target.Identifier,
				host:          target.Host,
				probeType:     documents[index].ProbeType,
				interval:      target.Pace.Interval,
				routeInterval: target.Pace.RouteInterval,
			},
			document: documents[index],
		})
	}
	return targets, nil
}

type recordedPings struct {
	reader  *pinglog.ObservationReader
	targets []*recordedTarget
	// since is the start of the displayed time. After the earlier pings have been read, it is the zero time,
	// because all later pings are new even if the clock was set back.
	since time.Time
	// network describes the internet connection at the time since. It is empty if it is unknown.
	network string
	// latestPingAt is the time of the latest ping, or the new time after the clock was set back.
	latestPingAt time.Time
}

func openRecordedPings(dataDirectory string, targets []*recordedTarget, since time.Time) (*recordedPings, error) {
	reader, err := pinglog.NewObservationReader(dataDirectory, since)
	if err != nil {
		return nil, err
	}
	return &recordedPings{reader: reader, targets: targets, since: since}, nil
}

func (pings *recordedPings) close() {
	pings.reader.Close()
}

// run polls the ping log and passes new pings to receive until ctx ends.
func (pings *recordedPings) run(ctx context.Context, receive func(probe.SamplingReport)) error {
	defer pings.close()
	pings.since = time.Time{}
	ticker := time.NewTicker(recordedPingsPause)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		observations, err := pings.read()
		if err != nil {
			return err
		}
		receive(probe.SamplingReport{Observations: observations})
	}
}

// read returns the observations that the recorder has added since the last call.
func (pings *recordedPings) read() ([]sampler.Observation, error) {
	var observations []sampler.Observation
	for {
		lines, err := pings.reader.Read()
		if err != nil || len(lines) == 0 {
			return observations, err
		}
		for _, line := range lines {
			pings.readDescription(line)
			for _, observation := range pings.withClockChange(line) {
				_, wasSetBack := observation.(sampler.ClockSetBack)
				if wasSetBack && !pings.since.IsZero() {
					pings.forget(observations)
					observations = nil
				}
				if pings.includes(observation) {
					observations = append(observations, observation)
				}
			}
		}
	}
}

// withClockChange returns the observations of a line. The recorder does not log that the clock was set back
// while the recorder was not running. In this case, its start time is earlier than the latest ping, and the
// function returns a ClockSetBack.
func (pings *recordedPings) withClockChange(line pinglog.Line) []sampler.Observation {
	observations := line.Observations
	if line.Targets != nil {
		startedAt := pinglog.TimeOfUnixSeconds(line.Targets.UnixSeconds)
		if pings.latestPingAt.Sub(startedAt) > sampler.ClockTolerance {
			observations = []sampler.Observation{sampler.ClockSetBack{From: pings.latestPingAt, To: startedAt}}
		}
	}
	for _, observation := range observations {
		switch observation := observation.(type) {
		case sampler.Ping:
			pings.latestPingAt = observation.SentAt
		case sampler.ClockSetBack:
			pings.latestPingAt = observation.To
		}
	}
	return observations
}

// forget discards the observations from before the clock was set back, because their times can be in the
// future. It retains only the latest network.
func (pings *recordedPings) forget(observations []sampler.Observation) {
	for _, observation := range observations {
		change, isChange := observation.(sampler.NetworkChange)
		if isChange {
			pings.network = change.Network.String()
		}
	}
}

// readDescription reads the measured targets from a line, and the network if it applies to the time before
// since.
func (pings *recordedPings) readDescription(line pinglog.Line) {
	started := line.FileStart
	switch {
	case line.Targets != nil:
		pings.readTargets(line.Targets.Targets)
	case started != nil:
		pings.readTargets(started.Targets)
		if started.Network != nil && !pinglog.TimeOfUnixSeconds(started.UnixSeconds).After(pings.since) {
			pings.network = started.Network.Description
		}
	}
	for _, observation := range line.Observations {
		change, isChange := observation.(sampler.NetworkChange)
		if isChange && !change.At.After(pings.since) {
			pings.network = change.Network.String()
		}
	}
}

// readTargets updates which targets the recorder measures.
func (pings *recordedPings) readTargets(documents []pinglog.TargetDocument) {
	for _, target := range pings.targets {
		target.isMeasured = slices.ContainsFunc(documents, func(document pinglog.TargetDocument) bool {
			return document.TargetIdentifier == target.document.TargetIdentifier && document.IsMeasuredAs(target.document)
		})
	}
}

func (pings *recordedPings) showsPingsTo(targetIdentifier string) bool {
	return slices.ContainsFunc(pings.targets, func(target *recordedTarget) bool {
		return target.isMeasured && target.document.TargetIdentifier == targetIdentifier
	})
}

// includes returns false for pings to other targets and for everything before the displayed time.
func (pings *recordedPings) includes(observation sampler.Observation) bool {
	switch observation := observation.(type) {
	case sampler.Ping:
		return !observation.SentAt.Before(pings.since) && pings.showsPingsTo(observation.TargetIdentifier)
	case sampler.RouteLength:
		return pings.showsPingsTo(observation.TargetIdentifier)
	case sampler.Pause:
		return observation.EndedAt.After(pings.since)
	case sampler.ClockSetBack:
		return !observation.To.Before(pings.since)
	case sampler.NetworkChange:
		return observation.At.After(pings.since)
	}
	return false
}

func (pings *recordedPings) heading() string {
	targets := textfmt.Count(len(pings.targets), "target")
	if len(pings.targets) == 1 {
		plan := pings.targets[0].plan
		targets = fmt.Sprintf("%s (%s)", plan.identifier, textfmt.Printable(plan.host))
	}
	return fmt.Sprintf("Deriba is displaying the pings that the recorder has sent to %s since %s. Press Ctrl-C to end the display.",
		targets, pings.since.Local().Format("15:04:05"))
}

// notes returns a note if the recorder is not running or does not measure all targets.
func (pings *recordedPings) notes(invocation *invocation) []string {
	_, err := newDaemonClient(invocation.paths.DaemonSocket.Path).status()
	if err != nil && !errors.Is(err, fs.ErrPermission) {
		return []string{"the recorder is not running. Start the recorder with `deriba start` to see new pings"}
	}
	var unmeasured []string
	for _, target := range pings.targets {
		if !target.isMeasured {
			unmeasured = append(unmeasured, target.plan.identifier)
		}
	}
	if len(unmeasured) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("the recorder does not measure %s yet. Run `deriba reload` to load the changed configuration",
		textfmt.JoinWithConjunction(unmeasured, "or"))}
}
