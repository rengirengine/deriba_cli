package pinglog

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"deriba/internal/link"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

var logStart = time.Date(2026, time.March, 2, 7, 30, 0, 0, time.UTC)

func pointerTo[Value any](value Value) *Value {
	return &value
}

func atSecond(second float64) time.Time {
	return logStart.Add(time.Duration(second * float64(time.Second)))
}

func numbered(record Record, number int64) []byte {
	return EncodeRecord(record, number).Text
}

var exampleTargets = []TargetDocument{
	{
		TargetIdentifier:     "Office.VPN",
		Title:                "VPN",
		Host:                 "vpn.example.com",
		ProbeType:            "ICMP",
		IPVersion:            pointerTo(4),
		IntervalSeconds:      1,
		RouteIntervalSeconds: pointerTo(5.0),
		Settings:             map[string]string{"packetsize": "56", "tos": "0"},
	},
	{
		TargetIdentifier: "Office.Site",
		Title:            "Site",
		Host:             "www.example.com",
		ProbeType:        "Curl",
		IntervalSeconds:  60,
		Settings:         map[string]string{"urlformat": "https://%host%/", "follow_redirects": "no"},
	},
}

var exampleNetwork = NetworkDocument{
	IsConnected:          true,
	InterfaceName:        pointerTo("en0"),
	IsWiFi:               pointerTo(true),
	GatewayAddresses:     []string{"192.168.1.1"},
	TunnelInterfaceNames: []string{"utun4"},
	Description:          "IPv4 through en0",
}

// exampleBatch contains each kind of observation.
func exampleBatch() Batch {
	network := sampler.Network{IPv4: "IPv4 through en0"}
	ping := func(second float64, outcome sampler.Outcome, reason sampler.Reason, message string) sampler.Ping {
		return sampler.Ping{
			TargetIdentifier: "Office.VPN",
			SentAt:           atSecond(second),
			Interval:         time.Second,
			Outcome:          outcome,
			Reason:           reason,
			Message:          message,
			Address:          "10.20.0.5",
		}
	}
	answered := ping(0.512, sampler.OutcomeAnswered, "", "")
	answered.RoundTripTime = 14123 * time.Microsecond
	router := answered
	router.HopNumber = 2
	router.Address = "192.0.2.1"
	router.SentAt = atSecond(0.5)
	return Batch{
		LinkReadings: []LinkReading{{
			MinuteStartedAt: logStart,
			Sample: link.Sample{
				InterfaceName:        "en0",
				TunnelInterfaceNames: []string{"utun4"},
				Throughput:           link.Throughput{ReceivedBitsPerSecond: 420000, SentBitsPerSecond: math.NaN()},
				WiFi:                 &link.WiFi{NetworkName: "Home", SignalDBm: -58, NoiseDBm: math.NaN(), TransmitRateMegabitsPerSecond: 867},
			},
		}},
		Observations: []sampler.Observation{
			answered,
			router,
			ping(1.5, sampler.OutcomeLost, sampler.ReasonNoAnswer, ""),
			sampler.NetworkChange{At: atSecond(2), Network: network},
			ping(2.5, sampler.OutcomeNotSent, sampler.ReasonSendFailed, "network is \"down\""),
			sampler.RouteLength{TargetIdentifier: "Office.VPN", At: atSecond(3), RouterCount: 8, DestinationHopNumber: 9},
			sampler.Pause{StartedAt: atSecond(4), EndedAt: atSecond(60), Cause: sampler.PausedBySleep},
			sampler.ClockSetBack{From: atSecond(61), To: atSecond(1)},
			ping(1.75, sampler.OutcomeDiscarded, sampler.ReasonSlept, ""),
		},
		Networks:      map[sampler.Network]NetworkDocument{network: exampleNetwork},
		CompleteUntil: atSecond(2),
	}
}

// exampleRecords contains each kind of record.
func exampleRecords() []Record {
	statistics := record.Statistics{
		Sent:                     60,
		Lost:                     2,
		NotSent:                  1,
		MeasuredSeconds:          60,
		LossPercent:              100.0 / 30,
		Reason:                   sampler.ReasonNoAnswer,
		Message:                  "",
		MedianMilliseconds:       14.12345,
		FastestMilliseconds:      12.9,
		SlowestMilliseconds:      31.2,
		JitterMilliseconds:       0.8,
		DistributionMilliseconds: []float64{12.9, 14.12345, 31.2},
	}
	unknown := record.Statistics{
		LossPercent:         math.NaN(),
		MedianMilliseconds:  math.NaN(),
		FastestMilliseconds: math.NaN(),
		SlowestMilliseconds: math.NaN(),
		JitterMilliseconds:  math.NaN(),
	}
	sample := link.Sample{
		InterfaceName: "en0",
		Throughput:    link.Throughput{ReceivedBitsPerSecond: 420000.123456, SentBitsPerSecond: 61000},
	}
	silence := record.Silence{
		TargetIdentifier: "Office.VPN",
		StartedAt:        atSecond(2.104),
		EndedAt:          atSecond(43.107),
		EndedBy:          record.EndedByAnswer,
		LostPings:        41,
		Reason:           sampler.ReasonNoAnswer,
		Address:          "10.20.0.5",
	}
	continuing := silence
	continuing.EndedAt = time.Time{}
	continuing.EndedBy = record.EndedByNothing
	return []Record{
		&FileStartedRecord{
			RecordHeader:         RecordHeader{Kind: KindFileStarted},
			Format:               FileFormat,
			UnixSeconds:          UnixSeconds(logStart),
			PreviousRecordNumber: 7,
			ComputerID:           "K7Q2V9M4X1C8",
			RetroVersion:         "1.0.0",
			OperatingSystem:      "darwin",
			UTCOffsetSeconds:     10800,
			Targets:              exampleTargets,
			Network:              &exampleNetwork,
			Silences:             []SilenceKey{{TargetIdentifier: "Office.VPN", StartedUnixSeconds: 1772436541.5}},
		},
		NewTargetsRecord(exampleTargets, logStart),
		NewNetworkRecord(atSecond(2), DescribeNetwork(sampler.Network{})),
		NewMinuteRecord(record.Minute{
			StartedAt: logStart,
			Link:      &sample,
			Targets: []record.TargetMinute{
				{
					TargetIdentifier:     "Office.VPN",
					Address:              "10.20.0.5",
					Statistics:           statistics,
					DestinationHopNumber: 9,
					Routers: []record.RouterMinute{
						{HopNumber: 1, Addresses: []string{"192.168.1.1"}, Statistics: statistics},
						{HopNumber: 2, Statistics: unknown},
					},
				},
				{TargetIdentifier: "Office.Site", Statistics: unknown},
			},
		}),
		NewSilenceRecord(continuing, "vpn.example.com", exampleNetwork),
		NewSilenceRecord(silence, "vpn.example.com", exampleNetwork),
		NewPauseRecord(record.Pause{StartedAt: atSecond(50), EndedAt: atSecond(110.5), Cause: sampler.PausedBySleep}),
		NewClockSetBackRecord(record.ClockSetBack{From: atSecond(3600), To: atSecond(0.5)}),
		exampleRoute("Office.VPN", "192.168.1.1", "10.20.0.1"),
	}
}

// TestTheLogHasTheFormOfItsVersion fails if the format of a line changes. Other programs, such as a server,
// could misinterpret the changed lines.
func TestTheLogHasTheFormOfItsVersion(t *testing.T) {
	var lines [][]byte
	for index, record := range exampleRecords() {
		lines = append(lines, numbered(record, int64(index+8)))
	}
	lines = append(lines, NewCodec().Encode(exampleBatch())...)
	got := joinLines(lines)
	path := filepath.Join("testdata", "format_1.jsonl")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the lines differ from %s. New fields are allowed. Increase FileFormat and add a file for any other change. The lines are now\n%s", path, got)
	}
}

func decodeAll(t *testing.T, codec *Codec, lines [][]byte) Batch {
	t.Helper()
	batch := Batch{Networks: map[sampler.Network]NetworkDocument{}}
	for _, text := range lines {
		line, err := codec.Decode(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if line.LinkReading != nil {
			batch.LinkReadings = append(batch.LinkReadings, *line.LinkReading)
		}
		batch.Observations = append(batch.Observations, line.Observations...)
		if line.Network != nil {
			batch.Networks[line.Observations[0].(sampler.NetworkChange).Network] = *line.Network
		}
		if !line.CompleteUntil.IsZero() {
			batch.CompleteUntil = line.CompleteUntil
		}
	}
	return batch
}

// requireSameBatch compares the links as JSON, because NaN values are not equal to each other.
func requireSameBatch(t *testing.T, got Batch, want Batch) {
	t.Helper()
	if !reflect.DeepEqual(got.Observations, want.Observations) {
		t.Errorf("got the observations\n%+v\nwant\n%+v", got.Observations, want.Observations)
	}
	if !reflect.DeepEqual(got.Networks, want.Networks) {
		t.Errorf("got the networks %+v, want %+v", got.Networks, want.Networks)
	}
	if !got.CompleteUntil.Equal(want.CompleteUntil) {
		t.Errorf("complete until %v, want %v", got.CompleteUntil, want.CompleteUntil)
	}
	gotLinks := encodeLine(linkDocuments(got))
	wantLinks := encodeLine(linkDocuments(want))
	if !bytes.Equal(gotLinks, wantLinks) {
		t.Errorf("got the links %s, want %s", gotLinks, wantLinks)
	}
}

func linkDocuments(batch Batch) map[int64]link.SampleDocument {
	documents := map[int64]link.SampleDocument{}
	for _, reading := range batch.LinkReadings {
		documents[reading.MinuteStartedAt.Unix()] = reading.Sample.Document()
	}
	return documents
}

func TestTheLinesGiveBackABatch(t *testing.T) {
	batch := exampleBatch()
	lines := NewCodec().Encode(batch)
	requireSameBatch(t, decodeAll(t, NewCodec(), lines), batch)
}

func TestTimesAreRoundedDown(t *testing.T) {
	ping := sampler.Ping{
		TargetIdentifier: "a",
		SentAt:           logStart.Add(1999999 * time.Nanosecond),
		Interval:         time.Second,
		Outcome:          sampler.OutcomeAnswered,
		RoundTripTime:    1999 * time.Nanosecond,
	}
	batch := Batch{Observations: []sampler.Observation{ping}, CompleteUntil: logStart.Add(2999999 * time.Nanosecond)}
	got := decodeAll(t, NewCodec(), NewCodec().Encode(batch))
	ping.SentAt = logStart.Add(time.Millisecond)
	ping.RoundTripTime = time.Microsecond
	want := Batch{
		Observations:  []sampler.Observation{ping},
		Networks:      map[sampler.Network]NetworkDocument{},
		CompleteUntil: logStart.Add(2 * time.Millisecond),
	}
	requireSameBatch(t, got, want)
}

// A codec that has read a file must not define the same numbers again when it continues the file.
func TestACodecContinuesAFile(t *testing.T) {
	batch := exampleBatch()
	lines := NewCodec().Encode(batch)
	restarted := NewCodec()
	decodeAll(t, restarted, lines)
	continuation := restarted.Encode(batch)
	for _, line := range continuation {
		if bytes.Contains(line, []byte(`"series"`)) || bytes.Contains(line, []byte(`"failure"`)) {
			t.Errorf("the file defines this twice: %s", line)
		}
	}
	reader := NewCodec()
	decodeAll(t, reader, lines)
	requireSameBatch(t, decodeAll(t, reader, continuation), batch)
}

// A damaged line can contain a definition. The codec must then define the series again with a number that the
// file does not use.
func TestADamagedDefinitionDoesNotMixUpThePings(t *testing.T) {
	series := func(identifier string) sampler.Ping {
		return sampler.Ping{
			TargetIdentifier: identifier,
			SentAt:           logStart,
			Interval:         time.Second,
			Outcome:          sampler.OutcomeAnswered,
		}
	}
	batch := Batch{Observations: []sampler.Observation{series("a"), series("b"), series("c")}, CompleteUntil: logStart}
	lines := NewCodec().Encode(batch)
	// Omit the definition of the first series. Decoding the pings then fails, because they refer to it.
	restarted := NewCodec()
	for _, line := range lines[1:] {
		_, _ = restarted.Decode(line)
	}
	continuation := restarted.Encode(batch)
	reader := NewCodec()
	for _, line := range lines[1:] {
		_, _ = reader.Decode(line)
	}
	got := decodeAll(t, reader, continuation)
	if !reflect.DeepEqual(got.Observations, batch.Observations) {
		t.Errorf("got %+v, want %+v", got.Observations, batch.Observations)
	}
}

func TestPingsWithoutTheirDefinitionAreAnError(t *testing.T) {
	for _, line := range []string{
		`{"from":1000,"until":2000,"pings":[[1,0,5]]}`,
		`{"from":1000,"unt`,
		``,
	} {
		_, err := NewCodec().Decode([]byte(line))
		if err == nil {
			t.Errorf("%q was accepted", line)
		}
	}
	codec := NewCodec()
	_, err := codec.Decode([]byte(`{"series":{"number":1,"target_identifier":"a"}}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = codec.Decode([]byte(`{"from":1000,"until":2000,"pings":[[1,0,-1]]}`))
	if err == nil {
		t.Error("a ping without the definition of its failure was accepted")
	}
}

func TestEachRecordIsDecodedAgain(t *testing.T) {
	for index, record := range exampleRecords() {
		line := numbered(record, int64(index+1))
		decoded, err := DecodeRecord(line)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded, record) {
			t.Errorf("got %+v, want %+v", decoded, record)
		}
	}
}

func TestEachKindHasAnExample(t *testing.T) {
	examples := map[RecordKind]bool{}
	for _, record := range exampleRecords() {
		examples[record.header().Kind] = true
	}
	for kind := range recordKinds {
		if !examples[kind] {
			t.Errorf("exampleRecords does not contain a record of the kind %s", kind)
		}
	}
	for _, record := range documentedRecords() {
		header, _ := decodeHeader(record.Text)
		delete(examples, header.Kind)
	}
	for kind := range examples {
		t.Errorf("wiki/json.md does not contain an example of the kind %s", kind)
	}
}

func TestEachResultHasAnIdentityOfItsOwn(t *testing.T) {
	identities := map[string]bool{}
	resultCount := 0
	for _, record := range exampleRecords() {
		identity := ResultIdentity(record)
		if record.header().Kind.IsResult() != (identity != "") {
			t.Errorf("a record of the kind %s has the identity %q", record.header().Kind, identity)
		}
		if identity != "" {
			identities[identity] = true
			resultCount++
		}
	}
	if len(identities) != resultCount {
		t.Errorf("%d results have only %d identities", resultCount, len(identities))
	}
}

func TestANetworkWithoutDetailsKeepsItsConnection(t *testing.T) {
	batch := Batch{Observations: []sampler.Observation{
		sampler.NetworkChange{At: logStart, Network: sampler.Network{IPv4: "IPv4 through en0"}},
	}}
	line, err := NewCodec().Decode(NewCodec().Encode(batch)[0])
	if err != nil {
		t.Fatal(err)
	}
	if line.Network == nil || !line.Network.IsConnected || line.Network.Description != "IPv4 through en0" {
		t.Errorf("the network is %+v", line.Network)
	}
}

func TestAMinuteContainsTheMessageOfItsTarget(t *testing.T) {
	statistics := record.Statistics{Reason: sampler.ReasonFailed, Message: "certificate has expired"}
	minute := NewMinuteRecord(record.Minute{Targets: []record.TargetMinute{{Statistics: statistics}, {}}})
	first := minute.Targets[0].Message
	if first == nil || *first != statistics.Message {
		t.Errorf("the message of the first target is %v, want %q", first, statistics.Message)
	}
	if minute.Targets[1].Message != nil {
		t.Errorf("the message of the second target is %q, want none", *minute.Targets[1].Message)
	}
}

// The recorder ends the silence of a target if IsMeasuredAs returns false for its new configuration.
func TestTheWayInWhichATargetIsMeasured(t *testing.T) {
	target := func(change func(*TargetDocument)) TargetDocument {
		document := TargetDocument{
			TargetIdentifier: "Office.VPN",
			Title:            "VPN",
			Host:             "vpn.example.com",
			ProbeType:        "TCPPing",
			IPVersion:        pointerTo(4),
			IntervalSeconds:  10,
			Settings:         map[string]string{"port": "443"},
		}
		change(&document)
		return document
	}
	original := target(func(*TargetDocument) {})
	for _, testCase := range []struct {
		name   string
		change func(*TargetDocument)
		want   bool
	}{
		{"nothing", func(*TargetDocument) {}, true},
		{"title", func(target *TargetDocument) { target.Title = "The VPN" }, true},
		{"interval", func(target *TargetDocument) { target.IntervalSeconds = 20 }, true},
		{"interval of the route", func(target *TargetDocument) { target.RouteIntervalSeconds = pointerTo(5.0) }, true},
		{"host", func(target *TargetDocument) { target.Host = "192.0.2.1" }, false},
		{"type of the probe", func(target *TargetDocument) { target.ProbeType = "Curl" }, false},
		{"IP version", func(target *TargetDocument) { target.IPVersion = pointerTo(6) }, false},
		{"unknown IP version", func(target *TargetDocument) { target.IPVersion = nil }, false},
		{"port", func(target *TargetDocument) { target.Settings["port"] = "80" }, false},
	} {
		if got := original.IsMeasuredAs(target(testCase.change)); got != testCase.want {
			t.Errorf("another %s: got %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

func TestLinesOfOtherKindsAreNotRecords(t *testing.T) {
	for _, line := range []string{
		`{"until":1000}`,
		`{"record_number":5,"kind":"a kind of a later version"}`,
		`{"record_number":5,"kind":"minu`,
	} {
		record, err := DecodeRecord([]byte(line))
		if record != nil || err != nil {
			t.Errorf("%s: got %v and the error %v, want neither", line, record, err)
		}
	}
}
