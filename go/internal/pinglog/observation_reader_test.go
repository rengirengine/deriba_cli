package pinglog

import (
	"slices"
	"testing"
	"time"

	"deriba/internal/sampler"
)

// appendPing adds a ping that was sent at logStart plus sinceStart. Tests use a different address in each
// file, so that series 1 has a different definition in each file.
func (log *testLog) appendPing(codec *Codec, sinceStart time.Duration, address string) {
	log.t.Helper()
	ping := sampler.Ping{
		TargetIdentifier: "Internet.A",
		SentAt:           logStart.Add(sinceStart),
		Interval:         time.Second,
		Outcome:          sampler.OutcomeAnswered,
		RoundTripTime:    12 * time.Millisecond,
		Address:          address,
	}
	batch := Batch{Observations: []sampler.Observation{ping}, CompleteUntil: ping.SentAt.Add(time.Second)}
	log.require(log.writer.Append(codec.Encode(batch)...))
}

func TestTheStartOfAFileAmongTheObservations(t *testing.T) {
	log := newTestLog(t)
	log.startFile()
	log.appendPing(NewCodec(), 30*time.Minute, "192.0.2.1")
	lines, err := log.newObservationReader(0).Read()
	log.require(err)
	if len(lines) < 2 || lines[0].FileStart == nil || lines[0].FileStart.UnixSeconds != UnixSeconds(logStart) {
		t.Fatalf("the log begins with %+v, want the start of its file", lines)
	}
	for _, line := range lines[1:] {
		if line.FileStart != nil {
			t.Errorf("the line %+v is not the start of a file", line)
		}
	}
}

func readAddresses(t *testing.T, reader *ObservationReader) []string {
	t.Helper()
	var addresses []string
	for {
		lines, err := reader.Read()
		if err != nil {
			t.Fatal(err)
		}
		if len(lines) == 0 {
			return addresses
		}
		for _, line := range lines {
			for _, observation := range line.Observations {
				addresses = append(addresses, observation.(sampler.Ping).Address)
			}
		}
	}
}

func (log *testLog) newObservationReader(sinceStart time.Duration) *ObservationReader {
	log.t.Helper()
	reader, err := NewObservationReader(log.directory, logStart.Add(sinceStart))
	log.require(err)
	log.t.Cleanup(reader.Close)
	return reader
}

func TestTheObservationsFromATimeOn(t *testing.T) {
	log := newTestLog(t)
	readerOfAnEmptyLog := log.newObservationReader(0)
	if addresses := readAddresses(t, readerOfAnEmptyLog); addresses != nil {
		t.Errorf("an empty log contains the pings %v", addresses)
	}
	addresses := []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"}
	var codec *Codec
	for hour, address := range addresses {
		log.startFile()
		codec = NewCodec()
		log.appendPing(codec, time.Duration(hour)*time.Hour+30*time.Minute, address)
	}
	for _, test := range []struct {
		sinceStart time.Duration
		want       []string
	}{
		{sinceStart: -24 * time.Hour, want: addresses},
		{sinceStart: 59 * time.Minute, want: addresses},
		{sinceStart: 60 * time.Minute, want: addresses[1:]},
		{sinceStart: 150 * time.Minute, want: addresses[2:]},
		{sinceStart: 24 * time.Hour, want: addresses[2:]},
	} {
		got := readAddresses(t, log.newObservationReader(test.sinceStart))
		if !slices.Equal(got, test.want) {
			t.Errorf("the pings since %v are %v, want %v", test.sinceStart, got, test.want)
		}
	}

	// The reader continues with the appended lines and skips the damaged one.
	reader := log.newObservationReader(150 * time.Minute)
	readAddresses(t, reader)
	log.require(log.writer.Append([]byte(`{"pings":[[9,0,1`)))
	log.appendPing(codec, 151*time.Minute, "192.0.2.4")
	if got := readAddresses(t, reader); !slices.Equal(got, []string{"192.0.2.4"}) {
		t.Errorf("the reader continues with %v, want the new ping alone", got)
	}
	if got := readAddresses(t, readerOfAnEmptyLog); len(got) != 4 {
		t.Errorf("the reader of the empty log has found %v, want all pings", got)
	}
}
