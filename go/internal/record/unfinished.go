package record

import (
	"time"
)

// RecordUnfinished records the unfinished silences and minutes as if the measurement ended now. All undecided
// lost pings count. It returns the time of the latest observation. The builder cannot be used afterwards.
func (builder *Builder) RecordUnfinished() time.Time {
	builder.processWaiting(nil)
	for _, target := range builder.targets {
		target.countHeldPings()
		target.recordEarlierSilences()
		if target.Silence != nil && target.Silence.LostPings >= silenceLength {
			target.recordSilence(target.Silence, EndedByNothing)
		}
	}
	for _, minute := range builder.minutes {
		builder.record(builder.finishedMinute(minute))
	}
	builder.minutes = nil
	return builder.now
}
