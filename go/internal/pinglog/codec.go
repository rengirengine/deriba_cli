// Package pinglog reads and writes the ping log. The log contains all pings of the last seven days and the
// results that the recorder calculated from them. It consists of files with JSON lines, one file per hour.
//
// A line that begins with a record_number is a record, such as the results of a minute. Other programs read
// the records, which wiki/json.md describes. The other lines contain the observations of the sampler, such as
// pings, in an internal format. After a crash, lines can be invalid JSON or lack a line break. Readers skip
// damaged lines.
//
// The second line of each file contains the state of the recorder's calculation at the start of the file.
// Only the recorder uses it.
package pinglog

import (
	"encoding/json"
	"fmt"
	"time"

	"deriba/internal/link"
	"deriba/internal/sampler"
)

// Batch contains observations that the recorder writes together.
type Batch struct {
	// LinkReadings precede the observations in the file, because CompleteUntil can complete the minute to which
	// they belong.
	LinkReadings []LinkReading
	Observations []sampler.Observation
	// Networks contains the details of the networks in the sampler.NetworkChange observations. DescribeNetwork
	// supplies the document of a network without details.
	Networks map[sampler.Network]NetworkDocument
	// CompleteUntil is the time before which all pings have ended (see sampler.Sampler.CompleteUntil).
	CompleteUntil time.Time
}

// LinkReading is a measurement of the network interface in the minute that began at MinuteStartedAt.
type LinkReading struct {
	MinuteStartedAt time.Time
	Sample          link.Sample
}

// Codec writes and reads the lines of one file. Pings refer to their series and their failure by numbers,
// which the file defines before their first use. A codec that has read a file can also continue it, because
// it stores these definitions.
type Codec struct {
	series   *numbering[seriesDefinition]
	failures *numbering[failureDefinition]
}

func NewCodec() *Codec {
	return &Codec{
		series:   newNumbering[seriesDefinition](),
		failures: newNumbering[failureDefinition](),
	}
}

// numbering assigns numbers to the definitions of a file.
type numbering[Definition comparable] struct {
	definitions   map[int]Definition
	numbers       map[Definition]int
	highestNumber int
}

func newNumbering[Definition comparable]() *numbering[Definition] {
	return &numbering[Definition]{
		definitions: map[int]Definition{},
		numbers:     map[Definition]int{},
	}
}

func (numbering *numbering[Definition]) define(number int, definition Definition) {
	numbering.definitions[number] = definition
	numbering.numbers[definition] = number
	numbering.highestNumber = max(numbering.highestNumber, number)
}

// numberOf returns the number of a definition. The second result is true if the definition is new and has
// received the next number.
func (numbering *numbering[Definition]) numberOf(definition Definition) (int, bool) {
	number, isDefined := numbering.numbers[definition]
	if isDefined {
		return number, false
	}
	number = numbering.highestNumber + 1
	numbering.define(number, definition)
	return number, true
}

// observationLine is a line with observations. Pings, FromUnixMilliseconds and UntilUnixMilliseconds occur
// together. Every other line contains exactly one of the remaining fields.
type observationLine struct {
	// FromUnixMilliseconds is the time of the first ping of the line.
	FromUnixMilliseconds int64 `json:"from,omitempty"`
	// UntilUnixMilliseconds is Batch.CompleteUntil. Only the last line of a batch contains it.
	UntilUnixMilliseconds int64        `json:"until,omitempty"`
	Pings                 []loggedPing `json:"pings,omitempty"`

	Series        *definedSeries     `json:"series,omitempty"`
	Failure       *definedFailure    `json:"failure,omitempty"`
	NetworkChange *loggedNetwork     `json:"network_change,omitempty"`
	RouteLength   *loggedRouteLength `json:"route_length,omitempty"`
	Pause         *loggedPause       `json:"pause,omitempty"`
	ClockSetBack  *loggedClockChange `json:"clock_set_back,omitempty"`
	LinkReading   *loggedLinkReading `json:"link_reading,omitempty"`
}

// loggedPing contains the number of the series, the milliseconds since FromUnixMilliseconds and the
// round-trip time in microseconds. For a failed ping, the third value is the negative number of its failure.
type loggedPing [3]int64

// seriesDefinition contains the properties that all pings of a series share.
type seriesDefinition struct {
	TargetIdentifier     string `json:"target_identifier"`
	HopNumber            int    `json:"hop_number"`
	Address              string `json:"address"`
	IntervalMilliseconds int64  `json:"interval_milliseconds"`
}

type definedSeries struct {
	Number int `json:"number"`
	seriesDefinition
}

// failureDefinition describes why a ping failed.
type failureDefinition struct {
	Outcome sampler.Outcome `json:"outcome"`
	Reason  sampler.Reason  `json:"reason"`
	Message string          `json:"message"`
}

type definedFailure struct {
	Number int `json:"number"`
	failureDefinition
}

type loggedNetwork struct {
	UnixMilliseconds int64           `json:"unix_milliseconds"`
	IPv4             string          `json:"ipv4"`
	IPv6             string          `json:"ipv6"`
	Network          NetworkDocument `json:"network"`
}

type loggedRouteLength struct {
	UnixMilliseconds     int64  `json:"unix_milliseconds"`
	TargetIdentifier     string `json:"target_identifier"`
	RouterCount          int    `json:"router_count"`
	DestinationHopNumber int    `json:"destination_hop_number"`
}

type loggedPause struct {
	StartedUnixMilliseconds int64              `json:"started_unix_milliseconds"`
	EndedUnixMilliseconds   int64              `json:"ended_unix_milliseconds"`
	Cause                   sampler.PauseCause `json:"cause"`
}

type loggedClockChange struct {
	FromUnixMilliseconds int64 `json:"from_unix_milliseconds"`
	ToUnixMilliseconds   int64 `json:"to_unix_milliseconds"`
}

type loggedLinkReading struct {
	MinuteStartUnixSeconds int64               `json:"minute_start_unix_seconds"`
	Link                   link.SampleDocument `json:"link"`
}

// Encode returns the lines of a batch. It rounds times down to milliseconds and round-trip times down to
// microseconds, and it omits sampler.Ping.Position.
func (codec *Codec) Encode(batch Batch) [][]byte {
	var lines lineList
	for _, reading := range batch.LinkReadings {
		lines.add(observationLine{LinkReading: &loggedLinkReading{
			MinuteStartUnixSeconds: reading.MinuteStartedAt.Unix(),
			Link:                   reading.Sample.Document(),
		}})
	}
	var pings []sampler.Ping
	for _, observation := range batch.Observations {
		ping, isPing := observation.(sampler.Ping)
		if isPing {
			pings = append(pings, ping)
			continue
		}
		if len(pings) > 0 {
			lines.add(codec.encodePings(&lines, pings))
			pings = nil
		}
		lines.add(encodeObservation(observation, batch.Networks))
	}
	last := codec.encodePings(&lines, pings)
	last.UntilUnixMilliseconds = batch.CompleteUntil.UnixMilli()
	lines.add(last)
	return lines
}

type lineList [][]byte

func (lines *lineList) add(value any) {
	*lines = append(*lines, encodeLine(value))
}

// encodePings returns the line of the pings. It first adds the missing definitions to lines.
func (codec *Codec) encodePings(lines *lineList, pings []sampler.Ping) observationLine {
	var line observationLine
	if len(pings) == 0 {
		return line
	}
	line.FromUnixMilliseconds = pings[0].SentAt.UnixMilli()
	for _, ping := range pings {
		result := ping.RoundTripTime.Microseconds()
		if ping.Outcome != sampler.OutcomeAnswered {
			result = -int64(codec.failureNumber(lines, ping))
		}
		line.Pings = append(line.Pings, loggedPing{
			int64(codec.seriesNumber(lines, ping)),
			ping.SentAt.UnixMilli() - line.FromUnixMilliseconds,
			result,
		})
	}
	return line
}

// seriesNumber returns the number of the series of a ping. It adds the definition to lines if the series is
// new.
func (codec *Codec) seriesNumber(lines *lineList, ping sampler.Ping) int {
	series := seriesDefinition{
		TargetIdentifier:     ping.TargetIdentifier,
		HopNumber:            ping.HopNumber,
		Address:              ping.Address,
		IntervalMilliseconds: ping.Interval.Milliseconds(),
	}
	number, isNew := codec.series.numberOf(series)
	if isNew {
		lines.add(observationLine{Series: &definedSeries{Number: number, seriesDefinition: series}})
	}
	return number
}

// failureNumber returns the number of the failure of a ping. It adds the definition to lines if the failure
// is new.
func (codec *Codec) failureNumber(lines *lineList, ping sampler.Ping) int {
	failure := failureDefinition{Outcome: ping.Outcome, Reason: ping.Reason, Message: ping.Message}
	number, isNew := codec.failures.numberOf(failure)
	if isNew {
		lines.add(observationLine{Failure: &definedFailure{Number: number, failureDefinition: failure}})
	}
	return number
}

// encodeObservation returns the line of any observation except a ping. encodePings combines pings into one
// line.
func encodeObservation(observation sampler.Observation, networks map[sampler.Network]NetworkDocument) observationLine {
	switch observation := observation.(type) {
	case sampler.NetworkChange:
		details, isKnown := networks[observation.Network]
		if !isKnown {
			details = DescribeNetwork(observation.Network)
		}
		return observationLine{NetworkChange: &loggedNetwork{
			UnixMilliseconds: observation.At.UnixMilli(),
			IPv4:             observation.Network.IPv4,
			IPv6:             observation.Network.IPv6,
			Network:          details,
		}}
	case sampler.RouteLength:
		return observationLine{RouteLength: &loggedRouteLength{
			UnixMilliseconds:     observation.At.UnixMilli(),
			TargetIdentifier:     observation.TargetIdentifier,
			RouterCount:          observation.RouterCount,
			DestinationHopNumber: observation.DestinationHopNumber,
		}}
	case sampler.Pause:
		return observationLine{Pause: &loggedPause{
			StartedUnixMilliseconds: observation.StartedAt.UnixMilli(),
			EndedUnixMilliseconds:   observation.EndedAt.UnixMilli(),
			Cause:                   observation.Cause,
		}}
	case sampler.ClockSetBack:
		return observationLine{ClockSetBack: &loggedClockChange{
			FromUnixMilliseconds: observation.From.UnixMilli(),
			ToUnixMilliseconds:   observation.To.UnixMilli(),
		}}
	}
	panic(fmt.Sprintf("pinglog: each kind of observation must have a line, but %T does not have one", observation))
}

// encodeLine returns the JSON text of a value without a line break.
func encodeLine(value any) []byte {
	line, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("pinglog: a line must not contain a value without a JSON form: %v", err))
	}
	return line
}

type Line struct {
	// RecordHeader is the zero value for lines with observations.
	RecordHeader
	// FileStart is set for the first line of a file, but only by ObservationReader.Read.
	FileStart *FileStartedRecord
	// Targets is set for records of the kind KindTargets. Such a record also marks the start of a sampling (see
	// record.Builder.Start).
	Targets      *TargetsRecord
	Observations []sampler.Observation
	// Network contains the details of a sampler.NetworkChange.
	Network     *NetworkDocument
	LinkReading *LinkReading
	// CompleteUntil is set for the last line of a batch.
	CompleteUntil time.Time
}

// Decode must receive the lines of a file in their order, because pings refer to earlier definitions.
func (codec *Codec) Decode(text []byte) (Line, error) {
	var decoded struct {
		RecordHeader
		observationLine
	}
	err := json.Unmarshal(text, &decoded)
	if err != nil {
		return Line{}, err
	}
	line := Line{RecordHeader: decoded.RecordHeader}
	observation := decoded.observation()
	switch {
	case line.Kind == KindTargets:
		line.Targets = &TargetsRecord{}
		err = json.Unmarshal(text, line.Targets)
	case line.RecordNumber != 0:
		// The other records contain results, which do not affect the calculation.
	case decoded.Series != nil:
		codec.series.define(decoded.Series.Number, decoded.Series.seriesDefinition)
	case decoded.Failure != nil:
		codec.failures.define(decoded.Failure.Number, decoded.Failure.failureDefinition)
	case decoded.LinkReading != nil:
		line.LinkReading = &LinkReading{
			MinuteStartedAt: time.Unix(decoded.LinkReading.MinuteStartUnixSeconds, 0).UTC(),
			Sample:          decoded.LinkReading.Link.Sample(),
		}
	case observation != nil:
		line.Observations = []sampler.Observation{observation}
		if decoded.NetworkChange != nil {
			line.Network = &decoded.NetworkChange.Network
		}
	default:
		line.Observations, err = codec.decodePings(decoded.observationLine)
		if decoded.UntilUnixMilliseconds != 0 {
			line.CompleteUntil = timeOfMilliseconds(decoded.UntilUnixMilliseconds)
		}
	}
	return line, err
}

// observation returns nil for pings and for lines without an observation.
func (line *observationLine) observation() sampler.Observation {
	switch {
	case line.NetworkChange != nil:
		return sampler.NetworkChange{
			At:      timeOfMilliseconds(line.NetworkChange.UnixMilliseconds),
			Network: sampler.Network{IPv4: line.NetworkChange.IPv4, IPv6: line.NetworkChange.IPv6},
		}
	case line.RouteLength != nil:
		return sampler.RouteLength{
			TargetIdentifier:     line.RouteLength.TargetIdentifier,
			At:                   timeOfMilliseconds(line.RouteLength.UnixMilliseconds),
			RouterCount:          line.RouteLength.RouterCount,
			DestinationHopNumber: line.RouteLength.DestinationHopNumber,
		}
	case line.Pause != nil:
		return sampler.Pause{
			StartedAt: timeOfMilliseconds(line.Pause.StartedUnixMilliseconds),
			EndedAt:   timeOfMilliseconds(line.Pause.EndedUnixMilliseconds),
			Cause:     line.Pause.Cause,
		}
	case line.ClockSetBack != nil:
		return sampler.ClockSetBack{
			From: timeOfMilliseconds(line.ClockSetBack.FromUnixMilliseconds),
			To:   timeOfMilliseconds(line.ClockSetBack.ToUnixMilliseconds),
		}
	}
	return nil
}

func (codec *Codec) decodePings(line observationLine) ([]sampler.Observation, error) {
	var pings []sampler.Observation
	for _, logged := range line.Pings {
		series, isDefined := codec.series.definitions[int(logged[0])]
		if !isDefined {
			return nil, fmt.Errorf("the file does not define the series %d", logged[0])
		}
		ping := sampler.Ping{
			TargetIdentifier: series.TargetIdentifier,
			HopNumber:        series.HopNumber,
			SentAt:           timeOfMilliseconds(line.FromUnixMilliseconds + logged[1]),
			Interval:         time.Duration(series.IntervalMilliseconds) * time.Millisecond,
			Outcome:          sampler.OutcomeAnswered,
			Address:          series.Address,
		}
		if logged[2] >= 0 {
			ping.RoundTripTime = time.Duration(logged[2]) * time.Microsecond
		} else {
			failure, isDefined := codec.failures.definitions[int(-logged[2])]
			if !isDefined {
				return nil, fmt.Errorf("the file does not define the failure %d", -logged[2])
			}
			ping.Outcome = failure.Outcome
			ping.Reason = failure.Reason
			ping.Message = failure.Message
		}
		pings = append(pings, ping)
	}
	return pings, nil
}

func timeOfMilliseconds(unixMilliseconds int64) time.Time {
	return time.UnixMilli(unixMilliseconds).UTC()
}
