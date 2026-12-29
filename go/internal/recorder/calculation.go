package recorder

import (
	"fmt"
	"slices"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

// stateVersion must be incremented when the JSON form of calculation changes, and also when the same lines
// lead to different results (see record.StateVersion).
const stateVersion = 2

// calculation converts the lines of the ping log into records. Its results depend only on these lines. Its
// JSON form is stored at the start of each log file.
type calculation struct {
	Builder *record.Builder `json:"builder"`
	// Targets contains the current targets. It is nil before the first Start.
	Targets []pinglog.TargetDocument `json:"targets"`
	// Networks contains the details of the networks to which later records can refer. The last entry is the
	// current network.
	Networks []knownNetwork `json:"networks"`
	Routes   routes         `json:"routes"`
}

type knownNetwork struct {
	Network sampler.Network         `json:"network"`
	Details pinglog.NetworkDocument `json:"details"`
}

// result is a calculated record.
type result struct {
	document pinglog.Record
	// minute is nil unless the record is a minute.
	minute *record.Minute
}

// newCalculation returns a calculation that begins at lastKnownMoment. The time without a recorder thus
// becomes a pause. The zero time is used for the first calculation in a data directory.
func newCalculation(lastKnownMoment time.Time) *calculation {
	calculation := &calculation{Builder: &record.Builder{}}
	if !lastKnownMoment.IsZero() {
		calculation.Builder.Start(nil, lastKnownMoment)
	}
	return calculation
}

// process returns the records that result from a line.
func (calculation *calculation) process(line pinglog.Line) []result {
	if line.Targets != nil {
		return calculation.start(line.Targets)
	}
	if calculation.Targets == nil {
		// Only damaged files contain observations before the first targets.
		return nil
	}
	if line.LinkReading != nil {
		calculation.Builder.AddLink(line.LinkReading.MinuteStartedAt, line.LinkReading.Sample)
	}
	for _, observation := range line.Observations {
		change, isNetworkChange := observation.(sampler.NetworkChange)
		if isNetworkChange {
			calculation.rememberNetwork(change.Network, *line.Network)
		}
		calculation.Builder.Add(observation)
	}
	if !line.CompleteUntil.IsZero() {
		calculation.Builder.Advance(line.CompleteUntil)
	}
	return calculation.takeResults()
}

// start begins the measurement of these targets. If a target keeps its identifier but is measured differently
// (see IsMeasuredAs), its current silence ends, as for a new target.
func (calculation *calculation) start(started *pinglog.TargetsRecord) []result {
	var identifiers []string
	var sameIdentifiers []string
	for _, target := range started.Targets {
		identifiers = append(identifiers, target.TargetIdentifier)
		earlier := calculation.findTarget(target.TargetIdentifier)
		if earlier != nil && earlier.IsMeasuredAs(target) {
			sameIdentifiers = append(sameIdentifiers, target.TargetIdentifier)
		}
	}
	startedAt := pinglog.TimeOfUnixSeconds(started.UnixSeconds)
	calculation.Builder.Start(sameIdentifiers, startedAt)
	results := calculation.takeResults()
	routesBeginAt := startedAt
	if calculation.Targets == nil {
		routesBeginAt = time.Time{}
	}
	calculation.Routes.startTargets(identifiers, sameIdentifiers, routesBeginAt)
	calculation.Targets = started.Targets
	calculation.Builder.Start(identifiers, startedAt)
	return results
}

func (calculation *calculation) findTarget(identifier string) *pinglog.TargetDocument {
	for index := range calculation.Targets {
		if calculation.Targets[index].TargetIdentifier == identifier {
			return &calculation.Targets[index]
		}
	}
	return nil
}

// rememberNetwork stores the details of the current network and removes the networks to which later records
// can no longer refer.
func (calculation *calculation) rememberNetwork(network sampler.Network, details pinglog.NetworkDocument) {
	needed := calculation.Builder.Networks()
	calculation.Networks = slices.DeleteFunc(calculation.Networks, func(known knownNetwork) bool {
		return known.Network == network || !slices.Contains(needed, known.Network)
	})
	calculation.Networks = append(calculation.Networks, knownNetwork{Network: network, Details: details})
}

// currentNetwork returns the details of the current network, or nil if the network has not been read yet.
func (calculation *calculation) currentNetwork() *pinglog.NetworkDocument {
	if len(calculation.Networks) == 0 {
		return nil
	}
	return &calculation.Networks[len(calculation.Networks)-1].Details
}

func (calculation *calculation) describeNetwork(network sampler.Network) pinglog.NetworkDocument {
	for _, known := range calculation.Networks {
		if known.Network == network {
			return known.Details
		}
	}
	return pinglog.DescribeNetwork(network)
}

// takeResults returns the new records of the builder. The record of a changed route follows the minute in
// which the change was detected.
func (calculation *calculation) takeResults() []result {
	var results []result
	for _, entry := range calculation.Builder.Take() {
		switch entry := entry.(type) {
		case record.Minute:
			results = append(results, result{document: pinglog.NewMinuteRecord(entry), minute: &entry})
			for _, change := range calculation.Routes.addMinute(entry) {
				results = append(results, result{document: change})
			}
		case record.Silence:
			results = append(results, result{document: calculation.describeSilence(entry)})
		case record.Pause:
			results = append(results, result{document: pinglog.NewPauseRecord(entry)})
		case record.ClockSetBack:
			results = append(results, result{document: pinglog.NewClockSetBackRecord(entry)})
			for _, route := range calculation.Routes.setClockBack(entry.To) {
				results = append(results, result{document: route})
			}
		case record.NetworkChange:
			calculation.Routes.changeNetwork(entry)
			results = append(results, result{document: pinglog.NewNetworkRecord(entry.At, calculation.describeNetwork(entry.Network))})
		default:
			panic(fmt.Sprintf("recorder: each kind of record must have a document, but %T does not have one", entry))
		}
	}
	return results
}

// openSilences returns the silences that have not ended according to their records.
func (calculation *calculation) openSilences() []pinglog.SilenceKey {
	silences := []pinglog.SilenceKey{}
	for _, silence := range calculation.Builder.OpenSilences() {
		silences = append(silences, pinglog.SilenceKey{
			TargetIdentifier:   silence.TargetIdentifier,
			StartedUnixSeconds: pinglog.UnixSeconds(silence.StartedAt),
		})
	}
	return silences
}

func (calculation *calculation) describeSilence(silence record.Silence) *pinglog.SilenceRecord {
	host := ""
	target := calculation.findTarget(silence.TargetIdentifier)
	if target != nil {
		host = target.Host
	}
	return pinglog.NewSilenceRecord(silence, host, calculation.describeNetwork(silence.Network))
}
