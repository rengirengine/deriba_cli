package record

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"deriba/internal/sampler"
)

// story passes pings to a Builder and compares the resulting records. The tests describe the pings as text.
// Each character represents one ping, and the pings are one second apart:
//
//	.    answered after 10 ms
//	1-9  answered after this number times 10 ms
//	x    lost
//	n    not sent, because the computer had no route
//	b    blocked by the computer
//	s    discarded by a sleep
//	_    a second without a ping
type story struct {
	t       *testing.T
	builder *Builder
	now     time.Time
	records []Record
}

var storyStart = time.Date(2026, time.January, 5, 8, 0, 0, 0, time.UTC)

// newStory starts the measurement at 08:00:00.
func newStory(t *testing.T, targetIdentifiers ...string) *story {
	t.Helper()
	story := &story{t: t, builder: &Builder{}, now: storyStart}
	story.builder.Start(targetIdentifiers, story.now)
	return story
}

// play adds several rows of pings that begin at the same time. A row consists of the name of a target and its
// pings, as in "a ..x.". The name "a/2" refers to the second router on the route to a.
func (story *story) play(rows ...string) {
	story.t.Helper()
	length := 0
	for _, row := range rows {
		name, pings, _ := strings.Cut(row, " ")
		length = max(length, len(pings))
		for second, symbol := range pings {
			story.addPing(name, story.now.Add(time.Duration(second)*time.Second), symbol)
		}
	}
	story.now = story.now.Add(time.Duration(length) * time.Second)
	story.builder.Advance(story.now)
	story.collect()
}

func (story *story) addPing(name string, sentAt time.Time, symbol rune) {
	identifier, hop, _ := strings.Cut(name, "/")
	hopNumber, _ := strconv.Atoi(hop)
	ping := sampler.Ping{
		TargetIdentifier: identifier,
		HopNumber:        hopNumber,
		SentAt:           sentAt,
		Interval:         time.Second,
		Address:          "address of " + name,
		Outcome:          sampler.OutcomeAnswered,
		RoundTripTime:    10 * time.Millisecond,
	}
	switch {
	case symbol == '_':
		return
	case symbol == 'x':
		ping.Outcome, ping.Reason = sampler.OutcomeLost, sampler.ReasonNoAnswer
	case symbol == 'n':
		ping.Outcome, ping.Reason = sampler.OutcomeNotSent, sampler.ReasonNoRoute
	case symbol == 'b':
		ping.Outcome, ping.Reason, ping.Message = sampler.OutcomeDiscarded, sampler.ReasonBlocked, "not permitted"
	case symbol == 's':
		ping.Outcome, ping.Reason = sampler.OutcomeDiscarded, sampler.ReasonSlept
	case symbol >= '1' && symbol <= '9':
		ping.RoundTripTime = time.Duration(symbol-'0') * 10 * time.Millisecond
	case symbol != '.':
		story.t.Fatalf("unknown symbol %q", symbol)
	}
	if ping.Outcome != sampler.OutcomeAnswered {
		ping.RoundTripTime = 0
	}
	story.builder.Add(ping)
}

func (story *story) sleep(duration time.Duration) {
	story.pause(duration, sampler.PausedBySleep)
}

func (story *story) pause(duration time.Duration, cause sampler.PauseCause) {
	story.builder.Add(sampler.Pause{StartedAt: story.now, EndedAt: story.now.Add(duration), Cause: cause})
	story.now = story.now.Add(duration)
	story.collect()
}

func (story *story) setClockBack(duration time.Duration) {
	story.builder.Add(sampler.ClockSetBack{From: story.now, To: story.now.Add(-duration)})
	story.now = story.now.Add(-duration)
	story.collect()
}

func (story *story) changeNetwork(network sampler.Network) {
	story.builder.Add(sampler.NetworkChange{At: story.now, Network: network})
}

// startAgain restarts the recorder after the given time.
func (story *story) startAgain(stoppedFor time.Duration, targetIdentifiers ...string) {
	story.now = story.now.Add(stoppedFor)
	story.builder.Start(targetIdentifiers, story.now)
	story.collect()
}

// collect takes the new records and replaces the builder with a copy that is restored from its JSON state.
// Thus, all stories also test the stored state.
func (story *story) collect() {
	story.t.Helper()
	story.records = append(story.records, story.builder.Take()...)
	story.builder = restored(story.t, story.builder)
}

func clock(moment time.Time) string {
	if moment.IsZero() {
		return "now"
	}
	return moment.Format("15:04:05")
}

func describe(record Record) string {
	switch record := record.(type) {
	case Minute:
		var targets []string
		for _, target := range record.Targets {
			targets = append(targets, describeStatistics(target.TargetIdentifier, target.Statistics))
			for _, router := range target.Routers {
				name := fmt.Sprintf("%s/%d", target.TargetIdentifier, router.HopNumber)
				targets = append(targets, describeStatistics(name, router.Statistics))
			}
		}
		return "minute " + record.StartedAt.Format("15:04") + ": " + strings.Join(targets, ", ")
	case Silence:
		return fmt.Sprintf("silence of %s from %s until %s (%s): %d %s",
			record.TargetIdentifier, clock(record.StartedAt), clock(record.EndedAt), record.EndedBy, record.LostPings, record.Reason)
	case Pause:
		return fmt.Sprintf("%s from %s until %s", record.Cause, clock(record.StartedAt), clock(record.EndedAt))
	case NetworkChange:
		return fmt.Sprintf("network at %s: %s", clock(record.At), record.Network)
	case ClockSetBack:
		return fmt.Sprintf("clock from %s to %s", clock(record.From), clock(record.To))
	}
	return "unknown record"
}

func describeStatistics(name string, statistics Statistics) string {
	text := fmt.Sprintf("%s %d sent %d lost", name, statistics.Sent, statistics.Lost)
	if statistics.NotSent > 0 {
		text += fmt.Sprintf(" %d not sent", statistics.NotSent)
	}
	return text
}

// requireRecords compares the records since the last call.
func (story *story) requireRecords(want ...string) {
	story.t.Helper()
	var got []string
	for _, record := range story.records {
		got = append(got, describe(record))
	}
	story.records = nil
	if !slices.Equal(got, want) {
		story.t.Fatalf("the records are\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
}

// requireSilences compares the silences that have ended and ignores all other records.
func (story *story) requireSilences(want ...string) {
	story.t.Helper()
	var got []string
	for _, entry := range story.records {
		silence, isSilence := entry.(Silence)
		if isSilence && silence.EndedBy != EndedByNothing {
			got = append(got, describe(silence))
		}
	}
	if !slices.Equal(got, want) {
		story.t.Errorf("the silences are\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
}

func (story *story) requireNetworksOfSilences(want ...sampler.Network) {
	story.t.Helper()
	var got []sampler.Network
	for _, entry := range story.records {
		silence, isSilence := entry.(Silence)
		if !isSilence {
			continue
		}
		got = append(got, silence.Network)
		if silence.Address != "address of "+silence.TargetIdentifier {
			story.t.Errorf("the silence from %s has the address %q", clock(silence.StartedAt), silence.Address)
		}
	}
	if !slices.Equal(got, want) {
		story.t.Errorf("the silences have the networks %q, want %q", got, want)
	}
}

func seconds(count int, symbol string) string {
	return strings.Repeat(symbol, count)
}

var (
	homeNetwork   = sampler.Network{IPv4: "home", IPv6: "home"}
	officeNetwork = sampler.Network{IPv4: "office"}
	noNetwork     = sampler.Network{}
)
