package recorder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/link"
	"deriba/internal/pinglog"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

// TestMain sets the same local time zone on all computers.
func TestMain(main *testing.M) {
	err := os.Setenv("TZ", "Europe/Istanbul")
	if err != nil {
		panic(err)
	}
	time.Local = time.FixedZone("Europe/Istanbul", 3*60*60)
	os.Exit(main.Run())
}

// storyStart is three minutes before the end of an hour. The second log file thus begins during the outage of
// the story.
var storyStart = time.Date(2026, time.March, 2, 7, 57, 0, 0, time.UTC)

func atSecond(second int) time.Time {
	return storyStart.Add(time.Duration(second) * time.Second)
}

// storyBatch is a batch of the sampler with the time of its receipt.
type storyBatch struct {
	receivedAt time.Time
	pinglog.Batch
}

var homeNetwork = sampler.Network{IPv4: "IPv4 through en0"}
var officeNetwork = sampler.Network{IPv4: "IPv4 through en7"}

var networkDetails = map[sampler.Network]pinglog.NetworkDocument{
	homeNetwork:   describeWithGateway(homeNetwork, "192.168.1.1"),
	officeNetwork: describeWithGateway(officeNetwork, "10.0.0.1"),
}

func describeWithGateway(network sampler.Network, gateway string) pinglog.NetworkDocument {
	document := pinglog.DescribeNetwork(network)
	document.GatewayAddresses = []string{gateway}
	return document
}

// storyTargets returns two targets. The route to the first one is measured.
func storyTargets() []pinglog.TargetDocument {
	routeInterval := 25.0
	return []pinglog.TargetDocument{
		{
			TargetIdentifier:     "Office",
			Title:                "Office",
			Host:                 "office.example.com",
			ProbeType:            "ICMP",
			IntervalSeconds:      5,
			RouteIntervalSeconds: &routeInterval,
			Settings:             map[string]string{"packetsize": "56"},
		},
		{
			TargetIdentifier: "Site",
			Title:            "Site",
			Host:             "www.example.com",
			ProbeType:        "TCPPing",
			IntervalSeconds:  5,
			Settings:         map[string]string{"port": "443"},
		},
	}
}

// storyBatches returns the batches of about 25 minutes. The office does not respond for 80 seconds, the
// computer changes to another network, and it sleeps for some minutes. Each batch corresponds to one log
// line, apart from definitions and batches with an event.
func storyBatches() []storyBatch {
	var batches []storyBatch
	report := func(second int, observations ...sampler.Observation) {
		batches = append(batches, storyBatch{
			receivedAt: atSecond(second).Add(1700 * time.Millisecond),
			Batch: pinglog.Batch{
				Observations:  observations,
				Networks:      networkDetails,
				CompleteUntil: atSecond(second + 1),
			},
		})
	}
	report(-1, sampler.NetworkChange{At: storyStart, Network: homeNetwork})
	report(0, sampler.RouteLength{
		TargetIdentifier:     "Office",
		At:                   storyStart,
		RouterCount:          1,
		DestinationHopNumber: 2,
	})
	const sleepsAt = 600
	const wakesAt = 1200
	for second := 0; second < 1500; second += 5 {
		if second == 400 {
			report(second-1, sampler.NetworkChange{At: atSecond(second), Network: officeNetwork}, sampler.RouteLength{
				TargetIdentifier:     "Office",
				At:                   atSecond(second),
				RouterCount:          1,
				DestinationHopNumber: 2,
			})
		}
		if second == sleepsAt {
			second = wakesAt
			report(second-1, sampler.Pause{StartedAt: atSecond(sleepsAt), EndedAt: atSecond(wakesAt), Cause: sampler.PausedBySleep})
		}
		office := storyPing("Office", second)
		isOfficeSilent := second >= 120 && second < 200
		isReconnecting := second >= wakesAt && second < wakesAt+20
		if isOfficeSilent || isReconnecting || second == 300 {
			lose(&office)
		}
		site := storyPing("Site", second)
		if isReconnecting {
			lose(&site)
		}
		observations := []sampler.Observation{office, site}
		if second%25 == 0 {
			router := storyPing("Office", second)
			router.HopNumber = 1
			router.Address = "192.168.1.1"
			observations = append(observations, router)
		}
		report(second, observations...)
		if second%60 == 55 {
			reading := link.Sample{Throughput: link.UnknownThroughput()}
			reading.InterfaceName = "en0"
			reading.Throughput.ReceivedBitsPerSecond = float64(second) * 1000
			latest := &batches[len(batches)-1]
			latest.LinkReadings = []pinglog.LinkReading{{MinuteStartedAt: atSecond(second).Truncate(time.Minute), Sample: reading}}
		}
	}
	return batches
}

func storyPing(targetIdentifier string, second int) sampler.Ping {
	return sampler.Ping{
		TargetIdentifier: targetIdentifier,
		SentAt:           atSecond(second),
		Interval:         5 * time.Second,
		Outcome:          sampler.OutcomeAnswered,
		RoundTripTime:    time.Duration(10+second%7) * time.Millisecond,
		Address:          "192.0.2.7",
	}
}

func lose(ping *sampler.Ping) {
	ping.Outcome = sampler.OutcomeLost
	ping.Reason = sampler.ReasonNoAnswer
	ping.RoundTripTime = 0
}

func testOptions(directory string) Options {
	return Options{DataDirectory: directory, RetroVersion: "1.0.0", Sync: safefile.Skip}
}

func open(t *testing.T, directory string, now time.Time) *Recorder {
	t.Helper()
	recorder, err := Open(testOptions(directory), now)
	if err != nil {
		t.Fatal(err)
	}
	return recorder
}

func start(t *testing.T, recorder *Recorder, targets []pinglog.TargetDocument, at time.Time) {
	t.Helper()
	err := recorder.Start(targets, at)
	if err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, recorder *Recorder, batches ...storyBatch) {
	t.Helper()
	for _, batch := range batches {
		err := recorder.Receive(batch.Batch, batch.receivedAt)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func closeRecorder(t *testing.T, recorder *Recorder) {
	t.Helper()
	err := recorder.Close()
	if err != nil {
		t.Fatal(err)
	}
}

// loggedRecord is a decoded record of the log.
type loggedRecord map[string]any

func (record loggedRecord) kind() pinglog.RecordKind {
	return pinglog.RecordKind(record["kind"].(string))
}

func decodeFreely(t *testing.T, line []byte) loggedRecord {
	t.Helper()
	var record loggedRecord
	err := json.Unmarshal(line, &record)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// readSilences returns the records of the only silence file.
func readSilences(t *testing.T, directory string) []loggedRecord {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "silences", "*.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("got the files %q and the error %v, want one file", paths, err)
	}
	content, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(content), []byte("\n"))
	var records []loggedRecord
	for _, line := range lines[1:] {
		records = append(records, decodeFreely(t, line))
	}
	return records
}

// readRecords returns the records of a log and requires that none are missing.
func readRecords(t *testing.T, directory string) []loggedRecord {
	t.Helper()
	records, areMissing := readLogOf(t, directory)
	if areMissing {
		t.Error("the log says that some of its records are missing")
	}
	return records
}

// readLogOf returns all records of a log and checks that their numbers increase. The second result is true if
// the log reports missing records.
func readLogOf(t *testing.T, directory string) ([]loggedRecord, bool) {
	t.Helper()
	lines, areMissing := readLinesOf(t, directory)
	var records []loggedRecord
	lastNumber := int64(0)
	for _, line := range lines {
		if line.Number <= lastNumber {
			t.Errorf("the number %d follows %d", line.Number, lastNumber)
		}
		lastNumber = line.Number
		records = append(records, decodeFreely(t, line.Text))
	}
	return records, areMissing
}

func readLinesOf(t *testing.T, directory string) ([]pinglog.RecordLine, bool) {
	t.Helper()
	reader, err := pinglog.NewRecordReader(directory, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var records []pinglog.RecordLine
	someAreMissing := false
	for {
		lines, areMissing, err := reader.Read()
		if err != nil {
			t.Fatal(err)
		}
		someAreMissing = someAreMissing || areMissing
		if len(lines) == 0 {
			return records, someAreMissing
		}
		records = append(records, lines...)
	}
}

// resultsOf returns the calculated records as one line of JSON each, without their numbers.
func resultsOf(t *testing.T, records []loggedRecord) string {
	t.Helper()
	var text bytes.Buffer
	for _, record := range records {
		if !record.kind().IsResult() {
			continue
		}
		delete(record, "record_number")
		line, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		text.Write(line)
		text.WriteByte('\n')
	}
	return text.String()
}

// describeHistory returns the minutes and hours of the story, one line per row.
func describeHistory(t *testing.T, directory string) string {
	t.Helper()
	store := history.NewStore(directory, safefile.Skip)
	now := atSecond(1500)
	minutes := history.Window{StartedAt: storyStart, EndedAt: atSecond(1500), RowLength: time.Minute}
	hours := history.Window{StartedAt: storyStart.Truncate(time.Hour), EndedAt: atSecond(180), RowLength: time.Hour}
	var text strings.Builder
	for _, window := range []history.Window{minutes, hours} {
		var problems []error
		describe := func(name string, series history.Series, err error) {
			problems = append(problems, err)
			for _, row := range series.Rows {
				fmt.Fprintf(&text, "%s %+v\n", name, row)
			}
		}
		office, err := store.ReadTarget("Office", window, now)
		describe("Office", office, err)
		site, err := store.ReadTarget("Site", window, now)
		describe("Site", site, err)
		router, err := store.ReadRouter("Office", 1, window, now)
		describe("Office/1", router, err)
		links, err := store.ReadLink(window, now)
		problems = append(problems, err)
		for _, row := range links.Rows {
			fmt.Fprintf(&text, "link %+v\n", row)
		}
		if err := errors.Join(problems...); err != nil {
			t.Fatal(err)
		}
	}
	return text.String()
}

func requireSameLines(t *testing.T, name string, got string, want string) {
	t.Helper()
	gotLines := strings.Split(got, "\n")
	wantLines := strings.Split(want, "\n")
	for index := range max(len(gotLines), len(wantLines)) {
		gotLine := lineAt(gotLines, index)
		wantLine := lineAt(wantLines, index)
		if gotLine != wantLine {
			t.Errorf("%s differ in line %d. Got\n%s\nwant\n%s", name, index+1, gotLine, wantLine)
			return
		}
	}
}

// lineAt returns an empty string if index is after the last line.
func lineAt(lines []string, index int) string {
	if index >= len(lines) {
		return ""
	}
	return lines[index]
}
