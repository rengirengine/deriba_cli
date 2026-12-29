// Package analysis evaluates the measurements of a connection. It locates problems and lists outages. The
// results are the documents of `deriba diagnose --json` and `deriba outages --json`.
//
// The package applies the rules of the packages diagnosis and outage. It does not read files, the
// configuration or the system clock. Instead, the caller provides these facts. This permits the evaluation of
// measurements from another computer.
package analysis

import (
	"time"

	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/timeline"
)

// UsualWindow is the length of the period before a window from which the usual values are calculated, such as
// the usual round-trip time of a target.
const UsualWindow = 7 * 24 * time.Hour

type Window struct {
	Start time.Time
	End   time.Time
}

// period returns the window in whole seconds, like the documents.
func (window Window) period() outage.Period {
	return outage.Period{
		StartUnixSeconds: float64(window.Start.Unix()),
		EndUnixSeconds:   float64(window.End.Unix()),
	}
}

type Facts struct {
	Window Window
	// Now is the time until which the computer reported its measurements. On the computer itself, it is the
	// current time. The sentences use its time zone.
	Now     time.Time
	Targets []Target
	// Records contains the silences of the targets, the networks of the computer and the lists of measured
	// targets. It must also include the period of the Rows before the window, and the networks of the
	// UsualWindow.
	Records pinglog.SilenceHistory
	// LinkRows contains the link data of the window and of the UsualWindow before it.
	LinkRows []LinkRow
	// MinutesStartedAt is the start of the period that is stored in minutes. Earlier rows are hours.
	MinutesStartedAt time.Time
	// Marks contains the events of the window, such as sleep of the computer.
	Marks []timeline.Mark
}

type Target struct {
	TargetIdentifier string
	ProbeName        string
	Host             string
	// IPVersion is 4 or 6, or 0 if the target is not restricted to one IP version.
	IPVersion int
	// MeasuresHops is true if the routers on the route to the target are also measured.
	MeasuresHops    bool
	IntervalSeconds float64
	// Rows contains the rows that overlap the window, in chronological order. It must also include the hour
	// before the window, because these rows show whether the recorder is running.
	Rows []Row
	// Hours contains the hours of the window and of the UsualWindow before it. Hours before a change of the host
	// or of the probe are excluded.
	Hours []Row
	// Statistics summarizes the pings of the window. Only Diagnose uses it.
	Statistics record.Statistics
	// Problem is the reason why the measurements cannot be read, or an empty string.
	Problem string
	// IsRemoved is true if the target was measured in the window but is no longer in the configuration. Diagnose
	// ignores such targets.
	IsRemoved bool
}

// Row contains the pings to a target in one minute or one hour.
type Row struct {
	outage.Row
	// Address is the latest address of the row, or an empty string if it is unknown.
	Address string
}

// LinkRow describes the link between the computer and its router in one minute or one hour. Unknown numbers
// are NaN.
type LinkRow struct {
	outage.Period
	// KnownMinutes is the number of minutes for which link data exists.
	KnownMinutes          int
	ReceivedBitsPerSecond float64
	SentBitsPerSecond     float64
	SignalDBm             float64
	NoiseDBm              float64
	// TunnelShare is the share of the row in which packets to the internet left the computer through a
	// point-to-point interface, for example through a VPN.
	TunnelShare float64
}
