package replay

// This file contains the targets of the laptop. The addresses are reserved for documentation (RFC 5737).

import (
	"fmt"
	"strings"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/sampler"
)

type target struct {
	document pinglog.TargetDocument
	address  string
	// distance is the hop number of the target.
	distance int
}

// targets contains the router at home, two servers on the internet with their routes, and the VPN server of
// an office.
var targets = []target{
	{
		document: describeTarget("Home.Router", "Router", routerAddress, "ICMP"),
		address:  routerAddress,
		distance: 1,
	},
	{
		document: withRoute(describeTarget("Internet.Alpha", "Alpha", "alpha.example.net", "Traceroute")),
		address:  "192.0.2.1",
		distance: routerCount + 1,
	},
	{
		document: withRoute(describeTarget("Internet.Beta", "Beta", "beta.example.net", "Traceroute")),
		address:  "192.0.2.2",
		distance: routerCount + 1,
	},
	{
		document: describeTarget("Office.VPN", "VPN", "vpn.example.com", "ICMP"),
		address:  "192.0.2.3",
		distance: routerCount + 1,
	},
}

var (
	pingPace  = sampler.Pace{Normal: time.Second, Saving: 5 * time.Second}
	routePace = sampler.Pace{Normal: 5 * time.Second, Saving: 25 * time.Second}
)

// describeTarget returns the same document that the recorder creates from the Configuration.
func describeTarget(identifier string, title string, host string, probeType string) pinglog.TargetDocument {
	document := pinglog.TargetDocument{
		TargetIdentifier: identifier,
		Title:            title,
		Host:             host,
		ProbeType:        probeType,
		IntervalSeconds:  pingPace.Normal.Seconds(),
		Settings:         probe.MeasurementSettings(probeType, probe.Settings{}, probe.Settings{}),
	}
	ipVersion := probe.FixedIPVersion(probeType, probe.Settings{}, host)
	if ipVersion != 0 {
		document.IPVersion = &ipVersion
	}
	return document
}

func withRoute(document pinglog.TargetDocument) pinglog.TargetDocument {
	interval := routePace.Normal.Seconds()
	document.RouteIntervalSeconds = &interval
	return document
}

func targetDocuments() []pinglog.TargetDocument {
	var documents []pinglog.TargetDocument
	for _, target := range targets {
		documents = append(documents, target.document)
	}
	return documents
}

// Configuration returns a configuration file with the targets of the laptop. With this file, the commands of
// Deriba can read the data directory.
func Configuration(dataDirectory string) string {
	var text strings.Builder
	fmt.Fprintf(&text, "*** General ***\ndatadir = %s\n\n*** Targets ***\nprobe = ICMP\n", dataDirectory)
	latestGroup := ""
	for _, target := range targets {
		group, name, _ := strings.Cut(target.document.TargetIdentifier, ".")
		if group != latestGroup {
			fmt.Fprintf(&text, "\n+ %s\n", group)
			latestGroup = group
		}
		fmt.Fprintf(&text, "\n++ %s\ntitle = %s\nhost = %s\nprobe = %s\n",
			name, target.document.Title, target.document.Host, target.document.ProbeType)
	}
	return text.String()
}

func newPlan() sampler.Plan {
	plan := sampler.Plan{RouteTurn: pingPace}
	for _, target := range targets {
		planned := sampler.Target{
			Identifier: target.document.TargetIdentifier,
			Pace:       pingPace,
			Timeout:    1500 * time.Millisecond,
		}
		if target.document.RouteIntervalSeconds != nil {
			planned.RoutePace = routePace
			planned.MaximumHops = 30
		}
		plan.Targets = append(plan.Targets, planned)
	}
	return plan
}

func findTarget(identifier string) target {
	for _, target := range targets {
		if target.document.TargetIdentifier == identifier {
			return target
		}
	}
	panic("replay: a request must name a target of the laptop")
}
