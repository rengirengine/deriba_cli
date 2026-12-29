package sampler

import "time"

type Reading struct {
	// Wall is the time of day. It continues while the computer sleeps and jumps when the clock is set.
	Wall time.Time
	// Awake is the time since the start of the program without the time during which the computer slept. It
	// never decreases.
	Awake time.Duration
}

// NewReading separates the two clocks that a result of time.Now contains, the wall clock and a monotonic
// clock that stops while the computer sleeps. Otherwise, the package time would compare times of day by the
// monotonic clock. The argument programStart is the result of an earlier call of time.Now.
func NewReading(now time.Time, programStart time.Time) Reading {
	return Reading{Wall: now.Round(0), Awake: now.Sub(programStart)}
}

// ClockTolerance is the largest difference between the two clocks that does not count as a sleep. The system
// corrects the time of day by small amounts while the computer is awake.
const ClockTolerance = 500 * time.Millisecond

// wallJump returns by how much the time of day advanced more than the time awake between two readings. The
// result is positive after a sleep and after the clock was set forward. It is negative after the clock was
// set back.
func wallJump(earlier Reading, later Reading) time.Duration {
	return later.Wall.Sub(earlier.Wall) - (later.Awake - earlier.Awake)
}

// schedule is a sequence of times on the clock Reading.Awake at a fixed interval.
type schedule struct {
	start    time.Duration
	interval time.Duration
	// dueAt is the next time of the sequence that has not been used.
	dueAt time.Duration
}

func newSchedule(start time.Duration, interval time.Duration) schedule {
	return schedule{start: start, interval: interval, dueAt: start}
}

// advance sets dueAt to the first time of the sequence that is at least half an interval after now. Without
// this minimum distance, a ping that waited for the address of its host would be followed immediately by the
// next one. Missed times are omitted.
func (schedule *schedule) advance(now time.Duration) {
	earliest := now + schedule.interval/2
	if earliest <= schedule.start {
		schedule.dueAt = schedule.start
		return
	}
	completeIntervals := (earliest - schedule.start) / schedule.interval
	schedule.dueAt = schedule.start + completeIntervals*schedule.interval
	if schedule.dueAt < earliest {
		schedule.dueAt += schedule.interval
	}
}

// change replaces the start and the interval. If both are unchanged, dueAt remains the same. A time that is
// already due also remains due, because its ping is waiting, for example for the first lookup.
func (schedule *schedule) change(start time.Duration, interval time.Duration, now time.Duration) {
	if schedule.start == start && schedule.interval == interval {
		return
	}
	schedule.start = start
	schedule.interval = interval
	if schedule.dueAt > now {
		schedule.advance(now)
	}
}
