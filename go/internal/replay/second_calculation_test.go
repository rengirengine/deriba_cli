package replay

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/record"
	"deriba/internal/sampler"
)

// This file calculates the minutes and silences independently of the package record. It implements the
// documented rules of that package with a simple and slow algorithm and does not share code with it.

// decisionDelay is how long a sequence of lost pings must last before a sleep to be counted.
const decisionDelay = time.Minute

// pingCounts contains the number of pings of a series in one minute.
type pingCounts struct {
	sent    int
	lost    int
	notSent int
}

// results contains the ping counts by series and minute, and one line per silence.
type results struct {
	counts   map[string]pingCounts
	silences []string
}

// rowKey identifies a series and a minute.
func rowKey(minute time.Time, targetIdentifier string, hopNumber int) string {
	return fmt.Sprintf("%s %s/%d", minute.Format(time.DateTime), targetIdentifier, hopNumber)
}

func (results *results) addMinute(minute record.Minute) {
	for _, target := range minute.Targets {
		results.addStatistics(rowKey(minute.StartedAt, target.TargetIdentifier, 0), target.Statistics)
		for _, router := range target.Routers {
			results.addStatistics(rowKey(minute.StartedAt, target.TargetIdentifier, router.HopNumber), router.Statistics)
		}
	}
}

func (results *results) addStatistics(key string, statistics record.Statistics) {
	results.addCounts(key, pingCounts{sent: statistics.Sent, lost: statistics.Lost, notSent: statistics.NotSent})
}

func (results *results) addCounts(key string, counts pingCounts) {
	if counts != (pingCounts{}) {
		results.counts[key] = counts
	}
}

func (got *results) require(t *testing.T, expected results) {
	t.Helper()
	if len(got.counts) < 1000 {
		t.Fatalf("only %d rows, so the test checks too little", len(got.counts))
	}
	differences := 0
	for key, want := range expected.counts {
		if got.counts[key] != want {
			differences++
			if differences <= 10 {
				t.Errorf("%s: %+v, want %+v", key, got.counts[key], want)
			}
		}
	}
	if len(got.counts) != len(expected.counts) || differences > 0 {
		t.Errorf("%d rows with %d differences, want %d rows", len(got.counts), differences, len(expected.counts))
	}
	slices.Sort(got.silences)
	slices.Sort(expected.silences)
	if !slices.Equal(got.silences, expected.silences) {
		t.Errorf("the silences are\n%s\nwant\n%s", strings.Join(got.silences, "\n"), strings.Join(expected.silences, "\n"))
	}
}

func expectedResults(pings []sampler.Ping, sleeps []sampler.Pause, networkChanges []sampler.NetworkChange) results {
	expected := results{counts: map[string]pingCounts{}}
	byTarget := map[string][]sampler.Ping{}
	for _, ping := range pings {
		if ping.Outcome != sampler.OutcomeDiscarded {
			byTarget[ping.TargetIdentifier] = append(byTarget[ping.TargetIdentifier], ping)
		}
	}
	for _, targetPings := range byTarget {
		slices.SortStableFunc(targetPings, func(first sampler.Ping, second sampler.Ping) int {
			return first.SentAt.Compare(second.SentAt)
		})
		awakeSince := playStart
		for _, sleep := range sleeps {
			end, _ := slices.BinarySearchFunc(targetPings, sleep.EndedAt, func(ping sampler.Ping, moment time.Time) int {
				return ping.SentAt.Compare(moment)
			})
			expected.addAwakeTime(targetPings[:end], awakeSince, sleep, networkChanges)
			targetPings = targetPings[end:]
			awakeSince = sleep.EndedAt
		}
	}
	return expected
}

// addAwakeTime adds the pings of one target between two sleeps, or between a sleep and the stop of the
// recorder.
func (results *results) addAwakeTime(pings []sampler.Ping, awakeSince time.Time, sleep sampler.Pause, networkChanges []sampler.NetworkChange) {
	counted := pingsThatCount(pings, awakeSince, sleep.StartedAt)
	var lostInRow []sampler.Ping
	for _, ping := range counted {
		key := rowKey(ping.SentAt.Truncate(time.Minute), ping.TargetIdentifier, ping.HopNumber)
		counts := results.counts[key]
		switch ping.Outcome {
		case sampler.OutcomeAnswered:
			counts.sent++
		case sampler.OutcomeLost:
			counts.sent++
			counts.lost++
		case sampler.OutcomeNotSent:
			counts.notSent++
		}
		results.counts[key] = counts
		if ping.HopNumber != 0 {
			continue
		}
		if ping.Outcome == sampler.OutcomeAnswered {
			results.addSilences(lostInRow, ping.SentAt, record.EndedByAnswer, networkChanges)
			lostInRow = nil
		} else {
			lostInRow = append(lostInRow, ping)
		}
	}
	endedBy := record.EndedBySleep
	if sleep.Cause == sampler.PausedByStop {
		endedBy = record.EndedByStop
	}
	results.addSilences(lostInRow, sleep.StartedAt, endedBy, networkChanges)
}

// addSilences adds the silences of a sequence of lost pings. The sequence contains several silences if the
// computer lost its network or reconnected in the meantime. A loss of the network shortly before a sleep does
// not count as a separate silence.
func (results *results) addSilences(lostInRow []sampler.Ping, endedAt time.Time, endedBy record.SilenceEnd, networkChanges []sampler.NetworkChange) {
	if len(lostInRow) == 0 {
		return
	}
	silence := record.Silence{TargetIdentifier: lostInRow[0].TargetIdentifier, StartedAt: lostInRow[0].SentAt}
	for _, change := range networkChanges {
		if change.At.Before(silence.StartedAt) {
			silence.Network = change.Network
			continue
		}
		if change.At.After(endedAt) {
			break
		}
		if change.Network == silence.Network {
			continue
		}
		pingsBefore, _ := slices.BinarySearchFunc(lostInRow, change.At, func(ping sampler.Ping, moment time.Time) int {
			return ping.SentAt.Compare(moment)
		})
		wasNoticedLate := !change.Network.IsConnected() && change.At.Sub(silence.StartedAt) <= 6*time.Second
		if pingsBefore >= 3 && !wasNoticedLate {
			results.addSilence(silence, change.At, record.EndedByNetworkChange, pingsBefore)
			silence.StartedAt = change.At
			lostInRow = lostInRow[pingsBefore:]
		}
		silence.Network = change.Network
	}
	leftBeforePause := endedBy != record.EndedByAnswer && !silence.Network.IsConnected() && endedAt.Sub(silence.StartedAt) < decisionDelay
	if len(lostInRow) >= 3 && !leftBeforePause {
		results.addSilence(silence, endedAt, endedBy, len(lostInRow))
	}
}

func (results *results) addSilence(silence record.Silence, endedAt time.Time, endedBy record.SilenceEnd, lostPings int) {
	silence.EndedAt = endedAt
	silence.EndedBy = endedBy
	silence.LostPings = lostPings
	results.silences = append(results.silences, describeSilence(silence))
}

// pingsThatCount removes lost pings after a wake and before a sleep that do not reveal anything about the
// network.
func pingsThatCount(pings []sampler.Ping, awakeSince time.Time, asleepAt time.Time) []sampler.Ping {
	countsFrom := awakeSince.Add(decisionDelay)
	var latestAnswerAt time.Time
	for _, ping := range pings {
		if ping.HopNumber != 0 || ping.Outcome != sampler.OutcomeAnswered {
			continue
		}
		latestAnswerAt = ping.SentAt
		if ping.SentAt.Before(countsFrom) {
			countsFrom = ping.SentAt
		}
	}
	var counted []sampler.Ping
	var lastRow []sampler.Ping
	for _, ping := range pings {
		isLost := ping.Outcome != sampler.OutcomeAnswered
		switch {
		case isLost && ping.SentAt.Before(countsFrom):
		case isLost && !ping.SentAt.Before(latestAnswerAt):
			lastRow = append(lastRow, ping)
		default:
			counted = append(counted, ping)
		}
	}
	// The final sequence of lost pings counts only if it lasted for one minute.
	if len(lastRow) > 0 && asleepAt.Sub(lastRow[0].SentAt) >= decisionDelay {
		counted = append(counted, lastRow...)
	}
	slices.SortStableFunc(counted, func(first sampler.Ping, second sampler.Ping) int {
		return first.SentAt.Compare(second.SentAt)
	})
	return counted
}
