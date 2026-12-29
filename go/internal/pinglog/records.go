package pinglog

// This file contains the records of the log as JSON documents. wiki/json.md
// describes their fields.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

type Record interface {
	header() *RecordHeader
}

// RecordHeader must be the first part of each record type, because recordPrefix identifies records by their
// first field.
type RecordHeader struct {
	// RecordNumber is larger than the numbers of all earlier records.
	RecordNumber int64      `json:"record_number"`
	Kind         RecordKind `json:"kind"`
}

func (header *RecordHeader) header() *RecordHeader {
	return header
}

type RecordKind string

const (
	KindFileStarted  RecordKind = "file_started"
	KindTargets      RecordKind = "targets"
	KindNetwork      RecordKind = "network"
	KindMinute       RecordKind = "minute"
	KindSilence      RecordKind = "silence"
	KindPause        RecordKind = "pause"
	KindClockSetBack RecordKind = "clock_set_back"
	KindRoute        RecordKind = "route"
)

// recordKinds describes each kind of record. A new kind also needs an example in exampleRecords and a
// description in wiki/json.md. If it is a result, it also needs an identity (see ResultIdentity). Tests check
// this.
var recordKinds = map[RecordKind]recordKind{
	KindFileStarted:  {newRecord: func() Record { return &FileStartedRecord{} }},
	KindTargets:      {newRecord: func() Record { return &TargetsRecord{} }},
	KindNetwork:      {newRecord: func() Record { return &NetworkRecord{} }, isResult: true},
	KindMinute:       {newRecord: func() Record { return &MinuteRecord{} }, isResult: true},
	KindSilence:      {newRecord: func() Record { return &SilenceRecord{} }, isResult: true},
	KindPause:        {newRecord: func() Record { return &PauseRecord{} }, isResult: true},
	KindClockSetBack: {newRecord: func() Record { return &ClockSetBackRecord{} }, isResult: true},
	KindRoute:        {newRecord: func() Record { return &RouteRecord{} }, isResult: true},
}

type recordKind struct {
	newRecord func() Record
	isResult  bool
}

// RecordLine is a record as it appears in the log. Several readers can share Text, so it must not be
// modified.
type RecordLine struct {
	Number int64
	Text   json.RawMessage
}

// IsResult returns true if the recorder calculates the records of this kind from the observations.
func (kind RecordKind) IsResult() bool {
	return recordKinds[kind].isResult
}

// EncodeRecord sets the number of the record and returns its line.
func EncodeRecord(record Record, number int64) RecordLine {
	record.header().RecordNumber = number
	return RecordLine{Number: number, Text: slices.Clip(encodeLine(record))}
}

// recordPrefix distinguishes records from the other lines of the log.
var recordPrefix = []byte(`{"record_number":`)

// decodeHeader returns false for lines that are not records.
func decodeHeader(line []byte) (RecordHeader, bool) {
	if !bytes.HasPrefix(line, recordPrefix) {
		return RecordHeader{}, false
	}
	var header RecordHeader
	err := json.Unmarshal(line, &header)
	return header, err == nil
}

// DecodeRecord returns nil without an error for a line that is not a record and for a kind that this version
// of Deriba does not support.
func DecodeRecord(line []byte) (Record, error) {
	header, isRecord := decodeHeader(line)
	if !isRecord {
		return nil, nil
	}
	kind, isKnown := recordKinds[header.Kind]
	if !isKnown {
		return nil, nil
	}
	record := kind.newRecord()
	err := json.Unmarshal(line, record)
	if err != nil {
		return nil, fmt.Errorf("Deriba cannot read a stored record of the kind %s: %w", header.Kind, err)
	}
	return record, nil
}

// FileFormat is the version of the log format. It must increase when programs for the previous format would
// misinterpret the lines.
const FileFormat = 1

// FileStartedRecord is the first line of each file. It repeats the current state, so programs can interpret a
// file without the files before it.
type FileStartedRecord struct {
	RecordHeader
	Format      int     `json:"format"`
	UnixSeconds float64 `json:"unix_seconds"`
	// PreviousRecordNumber is the last number before this file, or 0 in the
	// first file.
	PreviousRecordNumber int64  `json:"previous_record_number"`
	ComputerID           string `json:"computer_id"`
	RetroVersion         string `json:"retro_version"`
	OperatingSystem      string `json:"operating_system"`
	UTCOffsetSeconds     int    `json:"utc_offset_seconds"`
	// Targets is empty before the first sampling. Network is nil before the first check of the network.
	Targets []TargetDocument `json:"targets"`
	Network *NetworkDocument `json:"network"`
	// Silences contains the silences that are still open.
	Silences []SilenceKey `json:"silences"`
}

// SilenceKey identifies a silence. All records about the same silence have the same key.
type SilenceKey struct {
	TargetIdentifier   string  `json:"target_identifier"`
	StartedUnixSeconds float64 `json:"started_unix_seconds"`
}

// TargetsRecord marks the start of a sampling. Its targets are measured until the next record of this kind.
type TargetsRecord struct {
	RecordHeader
	UnixSeconds float64          `json:"unix_seconds"`
	Targets     []TargetDocument `json:"targets"`
}

func NewTargetsRecord(targets []TargetDocument, at time.Time) *TargetsRecord {
	return &TargetsRecord{
		RecordHeader: RecordHeader{Kind: KindTargets},
		UnixSeconds:  UnixSeconds(at),
		Targets:      append([]TargetDocument{}, targets...),
	}
}

type TargetDocument struct {
	TargetIdentifier string `json:"target_identifier"`
	Title            string `json:"title"`
	Host             string `json:"host"`
	ProbeType        string `json:"probe_type"`
	// IPVersion is nil if the target is measured over the IP version that is available on the network.
	IPVersion       *int    `json:"ip_version"`
	IntervalSeconds float64 `json:"interval_seconds"`
	// RouteIntervalSeconds is nil if the route of the target is not measured.
	RouteIntervalSeconds *float64 `json:"route_interval_seconds"`
	// Settings contains the settings that affect the measurement, such as the port (see
	// probe.MeasurementSettings).
	Settings map[string]string `json:"settings"`
}

// IsMeasuredAs returns true if the results of both targets are comparable. The title and the intervals are
// irrelevant.
func (target TargetDocument) IsMeasuredAs(other TargetDocument) bool {
	return target.Host == other.Host && target.ProbeType == other.ProbeType &&
		reflect.DeepEqual(target.IPVersion, other.IPVersion) && maps.Equal(target.Settings, other.Settings)
}

// NetworkRecord is a change of the path to the internet.
type NetworkRecord struct {
	RecordHeader
	UnixSeconds float64         `json:"unix_seconds"`
	Network     NetworkDocument `json:"network"`
}

func NewNetworkRecord(at time.Time, network NetworkDocument) *NetworkRecord {
	return &NetworkRecord{
		RecordHeader: RecordHeader{Kind: KindNetwork},
		UnixSeconds:  UnixSeconds(at),
		Network:      network,
	}
}

// NetworkDocument describes the path of the computer to the internet.
type NetworkDocument struct {
	IsConnected bool `json:"is_connected"`
	// InterfaceName is the interface that connects the computer to its router. InterfaceName and IsWiFi are nil
	// if they are unknown.
	InterfaceName *string `json:"interface_name"`
	IsWiFi        *bool   `json:"is_wifi"`
	// GatewayAddresses contains the addresses of the router.
	GatewayAddresses []string `json:"gateway_addresses"`
	// TunnelInterfaceNames contains the VPN interfaces through which packets to the internet leave the computer.
	TunnelInterfaceNames []string `json:"tunnel_interface_names"`
	// Description is a single line for display.
	Description string `json:"description"`
}

// IsSameAs returns true if at least one IP version uses the same path in both networks, like
// sampler.Network.IsSameAs. Description separates the paths of the IP versions with semicolons.
func (network NetworkDocument) IsSameAs(other NetworkDocument) bool {
	otherWays := strings.Split(other.Description, "; ")
	return slices.ContainsFunc(strings.Split(network.Description, "; "), func(way string) bool {
		return slices.Contains(otherWays, way)
	})
}

// DescribeNetwork returns the document of a network without details, such as the name of the interface.
func DescribeNetwork(network sampler.Network) NetworkDocument {
	return NetworkDocument{
		IsConnected:          network.IsConnected(),
		GatewayAddresses:     []string{},
		TunnelInterfaceNames: []string{},
		Description:          network.String(),
	}
}

type MinuteRecord struct {
	RecordHeader
	StartUnixSeconds int64                  `json:"start_unix_seconds"`
	Link             *link.SampleDocument   `json:"link"`
	Targets          []TargetMinuteDocument `json:"targets"`
}

type TargetMinuteDocument struct {
	TargetIdentifier string  `json:"target_identifier"`
	Address          *string `json:"address"`
	record.StatisticsDocument
	DistributionMilliseconds []float64              `json:"distribution_milliseconds"`
	Message                  *string                `json:"message"`
	DestinationHopNumber     *int                   `json:"destination_hop_number"`
	Routers                  []RouterMinuteDocument `json:"routers"`
}

type RouterMinuteDocument struct {
	HopNumber          int      `json:"hop_number"`
	Addresses          []string `json:"addresses"`
	Sent               int      `json:"sent"`
	Lost               int      `json:"lost"`
	NotSent            int      `json:"not_sent"`
	MedianMilliseconds *float64 `json:"median_milliseconds"`
}

func NewMinuteRecord(minute record.Minute) *MinuteRecord {
	document := &MinuteRecord{
		RecordHeader:     RecordHeader{Kind: KindMinute},
		StartUnixSeconds: minute.StartedAt.Unix(),
		Targets:          []TargetMinuteDocument{},
	}
	if minute.Link != nil {
		linkDocument := minute.Link.Document()
		linkDocument.ReceivedBitsPerSecond = jsonvalue.NullWhenNotFinite(math.Round(minute.Link.Throughput.ReceivedBitsPerSecond))
		linkDocument.SentBitsPerSecond = jsonvalue.NullWhenNotFinite(math.Round(minute.Link.Throughput.SentBitsPerSecond))
		document.Link = &linkDocument
	}
	for _, target := range minute.Targets {
		document.Targets = append(document.Targets, newTargetMinuteDocument(target))
	}
	return document
}

func newTargetMinuteDocument(target record.TargetMinute) TargetMinuteDocument {
	document := TargetMinuteDocument{
		TargetIdentifier:         target.TargetIdentifier,
		Address:                  jsonvalue.NullWhenZero(target.Address),
		StatisticsDocument:       target.Document(),
		DistributionMilliseconds: target.DistributionDocument(),
		Message:                  jsonvalue.NullWhenZero(target.Message),
		Routers:                  []RouterMinuteDocument{},
	}
	if target.DestinationHopNumber != 0 {
		document.DestinationHopNumber = &target.DestinationHopNumber
	}
	for _, router := range target.Routers {
		document.Routers = append(document.Routers, RouterMinuteDocument{
			HopNumber:          router.HopNumber,
			Addresses:          append([]string{}, router.Addresses...),
			Sent:               router.Sent,
			Lost:               router.Lost,
			NotSent:            router.NotSent,
			MedianMilliseconds: jsonvalue.RoundedOrNull(router.MedianMilliseconds),
		})
	}
	return document
}

// SilenceRecord is a period in which a target did not respond (see record.Silence).
type SilenceRecord struct {
	RecordHeader
	TargetIdentifier   string  `json:"target_identifier"`
	Host               string  `json:"host"`
	Address            *string `json:"address"`
	StartedUnixSeconds float64 `json:"started_unix_seconds"`
	// EndedUnixSeconds and EndedBy are nil while the silence continues.
	EndedUnixSeconds *float64        `json:"ended_unix_seconds"`
	EndedBy          *string         `json:"ended_by"`
	LostPings        int             `json:"lost_pings"`
	Reason           *string         `json:"reason"`
	Message          *string         `json:"message"`
	Network          NetworkDocument `json:"network"`
	// FollowsNetworkLoss is true if the computer lost its network immediately before the silence or at its
	// beginning.
	FollowsNetworkLoss bool `json:"follows_network_loss"`
}

// NewSilenceRecord expects the host of the target and the network at the start of the silence.
func NewSilenceRecord(silence record.Silence, host string, network NetworkDocument) *SilenceRecord {
	document := &SilenceRecord{
		RecordHeader:       RecordHeader{Kind: KindSilence},
		TargetIdentifier:   silence.TargetIdentifier,
		Host:               host,
		Address:            jsonvalue.NullWhenZero(silence.Address),
		StartedUnixSeconds: UnixSeconds(silence.StartedAt),
		EndedBy:            jsonvalue.NullWhenZero(string(silence.EndedBy)),
		LostPings:          silence.LostPings,
		Reason:             jsonvalue.NullWhenZero(string(silence.Reason)),
		Message:            jsonvalue.NullWhenZero(silence.Message),
		Network:            network,
		FollowsNetworkLoss: silence.FollowsNetworkLoss,
	}
	if silence.EndedBy != record.EndedByNothing {
		ended := UnixSeconds(silence.EndedAt)
		document.EndedUnixSeconds = &ended
	}
	return document
}

func (silence *SilenceRecord) Key() SilenceKey {
	return SilenceKey{TargetIdentifier: silence.TargetIdentifier, StartedUnixSeconds: silence.StartedUnixSeconds}
}

// Ended returns a copy of the record with the time and the cause of the end.
func (silence *SilenceRecord) Ended(endedAt time.Time, endedBy record.SilenceEnd) *SilenceRecord {
	ended := *silence
	endedUnixSeconds := UnixSeconds(endedAt)
	ended.EndedUnixSeconds = &endedUnixSeconds
	ended.EndedBy = jsonvalue.NullWhenZero(string(endedBy))
	return &ended
}

// PauseRecord is a period without measurements (see record.Pause).
type PauseRecord struct {
	RecordHeader
	StartedUnixSeconds float64            `json:"started_unix_seconds"`
	EndedUnixSeconds   float64            `json:"ended_unix_seconds"`
	Cause              sampler.PauseCause `json:"cause"`
}

func NewPauseRecord(pause record.Pause) *PauseRecord {
	return &PauseRecord{
		RecordHeader:       RecordHeader{Kind: KindPause},
		StartedUnixSeconds: UnixSeconds(pause.StartedAt),
		EndedUnixSeconds:   UnixSeconds(pause.EndedAt),
		Cause:              pause.Cause,
	}
}

// ClockSetBackRecord is written after the clock was set back (see record.ClockSetBack).
type ClockSetBackRecord struct {
	RecordHeader
	FromUnixSeconds float64 `json:"from_unix_seconds"`
	ToUnixSeconds   float64 `json:"to_unix_seconds"`
}

func NewClockSetBackRecord(change record.ClockSetBack) *ClockSetBackRecord {
	return &ClockSetBackRecord{
		RecordHeader:    RecordHeader{Kind: KindClockSetBack},
		FromUnixSeconds: UnixSeconds(change.From),
		ToUnixSeconds:   UnixSeconds(change.To),
	}
}

// RouteRecord is a route that differs from the previous route to the target. It is valid until the next
// RouteRecord of the target.
type RouteRecord struct {
	RecordHeader
	// UnixSeconds is the time from which the route is valid (see knownRoute.continueWith in the package
	// recorder).
	UnixSeconds      float64 `json:"unix_seconds"`
	TargetIdentifier string  `json:"target_identifier"`
	Route
}

type Route struct {
	// DestinationHopNumber is the hop number of the target. It is nil until the target has responded.
	DestinationHopNumber *int `json:"destination_hop_number"`
	// Hops contains the hops before the target. Hop n has the index n-1.
	Hops []RouteHop `json:"hops"`
}

type RouteHop struct {
	HopNumber int `json:"hop_number"`
	// Addresses is empty until a router has responded. It contains several addresses if routers share the
	// traffic.
	Addresses []string `json:"addresses"`
}

func NewRouteRecord(countsFrom time.Time, targetIdentifier string, route Route) *RouteRecord {
	return &RouteRecord{
		RecordHeader:     RecordHeader{Kind: KindRoute},
		UnixSeconds:      UnixSeconds(countsFrom),
		TargetIdentifier: targetIdentifier,
		Route:            route,
	}
}

// UnixSeconds returns a time as Unix seconds with three decimals.
func UnixSeconds(moment time.Time) float64 {
	return float64(moment.UnixMilli()) / 1000
}

// TimeOfUnixSeconds is the inverse function of UnixSeconds.
func TimeOfUnixSeconds(unixSeconds float64) time.Time {
	return timeOfMilliseconds(int64(math.Round(unixSeconds * 1000)))
}
