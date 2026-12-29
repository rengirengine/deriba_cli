package main

import (
	"context"
	"os"
	"os/signal"
	"slices"
	"time"

	"deriba/internal/probe"
	"deriba/internal/sampler"
)

const liveUsage = `usage: deriba live [options] HOST...
       deriba live --target TARGET [--last SPAN] [--config FILE] [--json]

Ping the hosts every second until you press Ctrl-C, for example to observe a
connection problem while it occurs. Deriba updates a table with the packet loss
and the round-trip times of all pings since the start. The median and the jitter
refer to the last 3,600 replies per host.

With --target, Deriba does not send its own pings. It displays the pings that
the recorder, its background program, sends to a server or router in your
configuration file and to the routers along the path.

Deriba does not store the results of this command. If the output is not a
terminal, Deriba prints the table once at the end. The exit status is 1 if one
of the hosts did not respond to any ping.

options:
  --count N           number of pings per host (by default, Deriba pings the
                      hosts until you press Ctrl-C)
  --interval SECONDS  time between two pings to the same host, from 0.1 to 60
                      (default 1). More than 10 hosts require at least 0.2.
  --route             also ping the routers along the path to the hosts every 5
                      seconds, plus one second for every host after the fifth.
                      If --interval is longer or if you use --count, --interval
                      also applies to the routers.
  --timeout SECONDS   time to wait for a reply (the default depends on the
                      probe)
  --probe TYPE        measurement method: ICMP (default), ICMPv6, TCPPing, DNS,
                      Curl, Traceroute or Traceroute6. The last two include
                      --route.
  --set NAME=VALUE    change a setting of the probe, such as --set port=443
                      (repeatable). List the settings with ` + "`deriba probes TYPE`" + `.
  --json              print the results as JSON, one document per line

options for the pings of the recorder:
  --target TARGET  show the pings to this target (repeatable)
  --last SPAN      also show the pings of this time span before now, such as 90
                   (seconds), 5m or 1h (default 5m, at most 1h)
  --config FILE    use this configuration file

examples:
  deriba live 1.1.1.1
  deriba live --route _gateway example.org
  deriba live --interval 0.2 --count 100 1.1.1.1 8.8.8.8
  deriba live --probe Curl --set urlformat=https://%host%/ www.apple.com
  deriba live --target Internet.Cloudflare --last 30m`

const liveUpdateInterval = time.Second

// livePlan describes the pings to display, which the command sends itself or reads from the recorder.
type livePlan struct {
	// heading contains the sentences above the table.
	heading string
	notes   []string
	targets []liveTargetPlan
	// startedAt is the start of the time that the summaries cover.
	startedAt time.Time
	// network describes the internet connection at startedAt. It is empty if the first sampler.NetworkChange
	// contains this information.
	network string
	// earlier contains the observations from before the start of the command.
	earlier []sampler.Observation
	// run passes the pings to receive until ctx ends or there are no more pings.
	run func(ctx context.Context, receive func(probe.SamplingReport)) error
}

type liveTargetPlan struct {
	identifier string
	host       string
	probeType  string
	// interval is the planned time between two pings to the host.
	interval time.Duration
	// routeInterval is the planned time between two pings to the same router on the route. It is 0 if the
	// routers are not measured.
	routeInterval time.Duration
}

func (plan livePlan) measuresRoutes() bool {
	return slices.ContainsFunc(plan.targets, func(target liveTargetPlan) bool {
		return target.routeInterval > 0
	})
}

// liveOutput prints the results during the measurement.
type liveOutput interface {
	start(line liveStartLine)
	update(events []liveEventLine, line liveUpdateLine)
	end(line liveUpdateLine)
}

func runLive(invocation *invocation, arguments []string) int {
	options, problem := parseLiveOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, liveUsage, problem)
	}
	var plan livePlan
	if len(options.targetQueries) > 0 {
		var status int
		plan, status = newRecordedPlan(invocation, options, time.Now())
		if status != exitSuccess {
			return status
		}
	} else {
		plan, problem = newHostPlan(options, time.Now())
		if problem != nil {
			return printUsageProblem(invocation, liveUsage, problem)
		}
		wrapper, hasWrapper := findProxyWrapper(invocation.environment)
		if hasWrapper {
			plan.notes = append(plan.notes, wrapper.note())
		}
	}
	interruptContext, stopListeningForInterrupt := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopListeningForInterrupt()
	return measureLive(interruptContext, invocation, newLiveOutput(invocation, options, plan), plan)
}

func newLiveOutput(invocation *invocation, options liveOptions, plan livePlan) liveOutput {
	if options.outputJSON {
		return liveJSONOutput{invocation: invocation}
	}
	return &liveTableOutput{invocation: invocation, plan: plan, screen: newTerminalScreen(invocation)}
}

// measureLive displays the pings of the plan until ctx ends or there are no more pings.
func measureLive(ctx context.Context, invocation *invocation, output liveOutput, plan livePlan) int {
	output.start(newLiveStartLine(plan))
	measurement := newLiveMeasurement(plan)
	printUpdate := func() {
		output.update(measurement.takeEvents(), measurement.takeLine(liveLineUpdate, time.Now()))
	}
	if len(plan.earlier) > 0 {
		measurement.receive(probe.SamplingReport{Observations: plan.earlier})
		printUpdate()
	}
	var failure error
	measurementContext, endMeasurement := context.WithCancel(context.Background())
	go func() {
		failure = plan.run(ctx, measurement.receive)
		endMeasurement()
	}()
	// Most pings are sent at whole seconds after the start. Each update follows half a second later, so that it
	// includes their replies.
	waitUntil(measurementContext, time.After(liveUpdateInterval/2))
	ticker := time.NewTicker(liveUpdateInterval)
	defer ticker.Stop()
	for measurementContext.Err() == nil {
		printUpdate()
		waitUntil(measurementContext, ticker.C)
	}
	measurement.end()
	printUpdate()
	lastLine := measurement.takeLine(liveLineEnd, time.Now())
	output.end(lastLine)
	if failure != nil {
		return printFailure(invocation, "%v", failure)
	}
	return liveExitStatus(lastLine)
}

func waitUntil(ctx context.Context, moment <-chan time.Time) {
	select {
	case <-moment:
	case <-ctx.Done():
	}
}

// liveExitStatus returns exitFailure if one of the hosts did not respond to any ping, as pingExitStatus does.
func liveExitStatus(lastLine liveUpdateLine) int {
	for _, target := range lastLine.Targets {
		if target.Summary.Lost == target.Summary.Sent {
			return exitFailure
		}
	}
	return exitSuccess
}
