package pinglog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"deriba/internal/link"
	"deriba/internal/record"
	"deriba/internal/sampler"
)

// documentedRecords returns the records that wiki/json.md shows as examples.
func documentedRecords() []RecordLine {
	minuteStart := time.Unix(1797919260, 0)
	distribution := []float64{
		12.9, 13.1, 13.3, 13.4, 13.6, 13.7, 13.8, 13.9, 14, 14.1,
		14.1, 14.2, 14.4, 14.5, 14.8, 15.2, 15.9, 17.3, 21.8, 31.2,
	}
	routerStatistics := record.Statistics{Sent: 12, MedianMilliseconds: 2.1}
	minute := record.Minute{
		StartedAt: minuteStart,
		Link: &link.Sample{
			InterfaceName: "en0",
			Throughput:    link.Throughput{ReceivedBitsPerSecond: 420000, SentBitsPerSecond: 61000},
			WiFi: &link.WiFi{
				NetworkName:                   "Home",
				AccessPoint:                   "aa:bb:cc:dd:ee:ff",
				Channel:                       36,
				BandGigahertz:                 5,
				ChannelWidthMegahertz:         80,
				SignalDBm:                     -58,
				NoiseDBm:                      -94,
				TransmitRateMegabitsPerSecond: 866,
				PHYMode:                       "802.11ac",
			},
		},
		Targets: []record.TargetMinute{{
			TargetIdentifier: "Office.VPN",
			Address:          "10.20.0.5",
			Statistics: record.Statistics{
				Sent:                     60,
				Lost:                     3,
				MeasuredSeconds:          60,
				LossPercent:              5,
				Reason:                   sampler.ReasonNoAnswer,
				MedianMilliseconds:       14.1,
				FastestMilliseconds:      12.9,
				SlowestMilliseconds:      31.2,
				JitterMilliseconds:       0.8,
				DistributionMilliseconds: distribution,
			},
			DestinationHopNumber: 9,
			Routers: []record.RouterMinute{{
				HopNumber:  1,
				Addresses:  []string{"192.168.1.1"},
				Statistics: routerStatistics,
			}},
		}},
	}
	home := exampleNetwork
	home.TunnelInterfaceNames = []string{}
	home.Description = "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1"
	target := exampleTargets[0]
	target.ProbeType = "Traceroute"
	targets := []TargetDocument{target}
	silence := record.Silence{
		TargetIdentifier: "Office.VPN",
		StartedAt:        time.UnixMilli(1797919382104),
		EndedAt:          time.UnixMilli(1797919423107),
		EndedBy:          record.EndedByAnswer,
		LostPings:        41,
		Reason:           sampler.ReasonNoAnswer,
		Address:          "10.20.0.5",
	}
	destinationHopNumber := 4
	route := Route{
		DestinationHopNumber: &destinationHopNumber,
		Hops: []RouteHop{
			{HopNumber: 1, Addresses: []string{"192.168.1.1"}},
			{HopNumber: 2, Addresses: []string{}},
			{HopNumber: 3, Addresses: []string{"10.20.0.1", "10.20.0.2"}},
		},
	}
	pause := record.Pause{
		StartedAt: time.UnixMilli(1797919512480),
		EndedAt:   time.UnixMilli(1797923100210),
		Cause:     sampler.PausedBySleep,
	}
	clockChange := record.ClockSetBack{From: time.UnixMilli(1797923105310), To: time.UnixMilli(1797919505310)}
	started := &FileStartedRecord{
		RecordHeader:         RecordHeader{Kind: KindFileStarted},
		Format:               FileFormat,
		UnixSeconds:          1797919200.2,
		PreviousRecordNumber: 1797919191873,
		ComputerID:           "K7Q2V9M4X1C8T5N3R6W2Y4Z7AB",
		RetroVersion:         "1.0.0",
		OperatingSystem:      "darwin",
		UTCOffsetSeconds:     10800,
		Targets:              targets,
		Network:              &home,
		Silences:             []SilenceKey{{TargetIdentifier: "Office.VPN", StartedUnixSeconds: 1797919082.51}},
	}
	return []RecordLine{
		EncodeRecord(NewMinuteRecord(minute), 1797919321498),
		EncodeRecord(NewSilenceRecord(silence, "vpn.example.com", home), 1797919423140),
		EncodeRecord(NewRouteRecord(minuteStart, "Office.VPN", route), 1797919321499),
		EncodeRecord(NewPauseRecord(pause), 1797923105310),
		EncodeRecord(NewClockSetBackRecord(clockChange), 1797923105311),
		EncodeRecord(NewNetworkRecord(time.UnixMilli(1797923101300), home), 1797923102410),
		EncodeRecord(NewTargetsRecord(targets, time.UnixMilli(1797923400020)), 1797923400020),
		EncodeRecord(started, 1797919200200),
	}
}

var codeBlock = regexp.MustCompile("(?s)```json\n(.*?)```")

func TestTheDocumentationShowsTheRecords(t *testing.T) {
	document, err := os.ReadFile("../../../wiki/json.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, isFound := bytes.Cut(document, []byte("\n## `deriba records`\n"))
	if !isFound {
		t.Fatal("wiki/json.md does not describe Deriba records")
	}
	section, _, _ = bytes.Cut(section, []byte("\n## "))
	examples := codeBlock.FindAllSubmatch(section, -1)
	records := documentedRecords()
	if len(examples) != len(records) {
		t.Fatalf("wiki/json.md contains %d examples of records, want %d", len(examples), len(records))
	}
	for index, record := range records {
		header, _ := decodeHeader(record.Text)
		if !bytes.Contains(section, fmt.Appendf(nil, "\n| `%s` |", header.Kind)) {
			t.Errorf("wiki/json.md does not say when the recorder writes a record of the kind %s", header.Kind)
		}
		var example bytes.Buffer
		err := json.Compact(&example, examples[index][1])
		if err != nil {
			t.Fatalf("example %d is not JSON: %v", index+1, err)
		}
		if !bytes.Equal(example.Bytes(), record.Text) {
			t.Errorf("wiki/json.md contains\n%s\nbut the record is\n%s", example.Bytes(), record.Text)
		}
	}
}
