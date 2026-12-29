package pinglog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/record"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

func openSilences(t *testing.T, directory string) *Archive {
	t.Helper()
	archive, err := OpenSilenceArchive(directory, safefile.Skip)
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

func addRecord(t *testing.T, archive *Archive, record Record, number int64) {
	t.Helper()
	err := archive.Add(EncodeRecord(record, number))
	if err != nil {
		t.Fatal(err)
	}
}

// requireArchive compares the record numbers of each file with want.
func requireArchive(t *testing.T, directory string, want ...[]int64) {
	t.Helper()
	files, err := listFiles(directory)
	if err != nil {
		t.Fatal(err)
	}
	var got [][]int64
	for _, file := range files {
		start, records, err := readArchiveFile(file)
		if err != nil || start.Format != archiveFormat {
			t.Fatalf("%s begins with %+v (%v)", file.path, start, err)
		}
		var numbers []int64
		for _, archived := range records {
			numbers = append(numbers, archived.record.header().RecordNumber)
		}
		got = append(got, numbers)
	}
	if !slices.EqualFunc(got, want, slices.Equal[[]int64]) {
		t.Errorf("the files contain the records %v, want %v", got, want)
	}
}

// fillNewestFile enlarges the newest file to its maximum size, so the next record starts another file.
func fillNewestFile(t *testing.T, archive *Archive) {
	t.Helper()
	err := os.Truncate(archive.newest.path, maximumArchiveFileBytes)
	if err != nil {
		t.Fatal(err)
	}
}

// exampleSilence returns a silence of one hour. With record.EndedByNothing, the silence is still open.
func exampleSilence(targetIdentifier string, startedAt time.Time, endedBy record.SilenceEnd) Record {
	silence := record.Silence{
		TargetIdentifier: targetIdentifier,
		StartedAt:        startedAt,
		EndedAt:          startedAt.Add(time.Hour),
		EndedBy:          endedBy,
	}
	return NewSilenceRecord(silence, "vpn.example.com", exampleNetwork)
}

func TestTheArchiveKeepsWhatExplainsAnOutage(t *testing.T) {
	directory := t.TempDir()
	silences := filepath.Join(directory, "silences")
	otherNetwork := exampleNetwork
	otherNetwork.TunnelInterfaceNames = []string{}
	disconnected := DescribeNetwork(sampler.Network{})
	silence := exampleSilence("Office.VPN", logStart, record.EndedByAnswer)
	archive := openSilences(t, directory)
	addRecord(t, archive, NewTargetsRecord(exampleTargets, logStart), 1)
	addRecord(t, archive, NewNetworkRecord(logStart, exampleNetwork), 2)
	addRecord(t, archive, NewMinuteRecord(record.Minute{StartedAt: logStart}), 3)
	addRecord(t, archive, NewNetworkRecord(logStart, disconnected), 4)
	addRecord(t, archive, NewNetworkRecord(atSecond(9), exampleNetwork), 5)
	addRecord(t, archive, silence, 6)
	addRecord(t, archive, NewTargetsRecord(exampleTargets, atSecond(9)), 7)
	addRecord(t, archive, NewPauseRecord(record.Pause{StartedAt: logStart, EndedAt: atSecond(9)}), 8)
	requireArchive(t, silences, []int64{1, 2, 6})
	// Another recorder continues the archive and adds the records of the log again.
	archive = openSilences(t, directory)
	if archive.LastRecordNumber() != 6 {
		t.Errorf("the last number is %d, want 6", archive.LastRecordNumber())
	}
	addRecord(t, archive, silence, 6)
	addRecord(t, archive, NewTargetsRecord(exampleTargets, atSecond(9)), 7)
	addRecord(t, archive, NewNetworkRecord(atSecond(9), exampleNetwork), 9)
	addRecord(t, archive, NewNetworkRecord(atSecond(9), otherNetwork), 10)
	addRecord(t, archive, NewTargetsRecord(exampleTargets[:1], atSecond(9)), 11)
	requireArchive(t, silences, []int64{1, 2, 6, 10, 11})
}

func TestTheArchiveContinuesAfterAnUnfinishedLine(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByAnswer), 1)
	content, err := os.ReadFile(archive.newest.path)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(archive.newest.path, content[:len(content)-20], 0o644)
	if err != nil {
		t.Fatal(err)
	}
	archive = openSilences(t, directory)
	addRecord(t, archive, exampleSilence("Office.VPN", atSecond(9), record.EndedByAnswer), 2)
	requireArchive(t, archive.directory, []int64{2})
}

// The archive is not writable at first. The next successful call of Sync or Add writes the waiting records.
func TestRecordsWaitForTheArchive(t *testing.T) {
	directory := t.TempDir()
	obstacle := filepath.Join(directory, "silences")
	err := os.WriteFile(obstacle, nil, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	archive := &Archive{
		archiveKind: silenceArchive,
		directory:   obstacle,
		sync:        safefile.Skip,
		latest:      map[string]archivedRecord{},
	}
	add := func(second float64, number int64) error {
		return archive.Add(EncodeRecord(exampleSilence("Office.VPN", atSecond(second), record.EndedByAnswer), number))
	}
	for number := range int64(2) {
		err = add(float64(number), number+1)
		if err == nil {
			t.Fatal("a silence was written into a file that is not a directory")
		}
	}
	if archive.Sync() == nil {
		t.Error("the archive is safe although two silences wait")
	}
	err = os.Remove(obstacle)
	if err != nil {
		t.Fatal(err)
	}
	err = archive.Sync()
	if err != nil {
		t.Fatal(err)
	}
	requireArchive(t, archive.directory, []int64{1, 2})
	err = add(9, 3)
	if err != nil {
		t.Fatal(err)
	}
	requireArchive(t, archive.directory, []int64{1, 2, 3})
}

// The computer changes its network while the archive is not writable, and then returns to the previous network.
// The archive must end with this network.
func TestAReturnToTheNetworkBeforeAFailedWrite(t *testing.T) {
	archive := openSilences(t, t.TempDir())
	otherNetwork := exampleNetwork
	otherNetwork.TunnelInterfaceNames = []string{}
	addRecord(t, archive, NewNetworkRecord(logStart, exampleNetwork), 1)
	directory, newest := archive.directory, archive.newest
	archive.directory, archive.newest = newest.path, nil
	if archive.Add(EncodeRecord(NewNetworkRecord(atSecond(1), otherNetwork), 2)) == nil {
		t.Fatal("a network was written into a file that is not a directory")
	}
	archive.directory, archive.newest = directory, newest
	addRecord(t, archive, NewNetworkRecord(atSecond(2), exampleNetwork), 3)
	addRecord(t, archive, NewNetworkRecord(atSecond(3), exampleNetwork), 4)
	requireArchive(t, directory, []int64{1, 2, 3})
}

// The user deletes the archive. The next file repeats the latest record on each topic.
func TestADeletedArchiveBeginsAgain(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	addRecord(t, archive, NewTargetsRecord(exampleTargets, logStart), 1)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByNothing), 2)
	addRecord(t, archive, exampleSilence("Office.Site", logStart, record.EndedByAnswer), 3)
	err := os.RemoveAll(archive.directory)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		err = archive.Sync()
		if err != nil {
			t.Fatal(err)
		}
	}
	requireArchive(t, archive.directory, []int64{1, 2})
}

// Each file repeats the records that are necessary to interpret it without the files before it.
func TestAFullFileOfAnArchiveIsFollowedByAnother(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	addRecord(t, archive, NewTargetsRecord(exampleTargets, logStart), 1)
	addRecord(t, archive, NewNetworkRecord(logStart, exampleNetwork), 2)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByNothing), 3)
	addRecord(t, archive, exampleSilence("Office.Site", logStart, record.EndedByNothing), 4)
	addRecord(t, archive, exampleSilence("Office.Site", logStart, record.EndedByAnswer), 5)
	fillNewestFile(t, archive)
	addRecord(t, archive, exampleSilence("Office.Site", atSecond(60), record.EndedByAnswer), 6)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByAnswer), 7)
	fillNewestFile(t, archive)
	archive = openSilences(t, directory)
	addRecord(t, archive, exampleSilence("Office.Site", atSecond(120), record.EndedByAnswer), 8)
	requireArchive(t, archive.directory, []int64{1, 2, 3, 4, 5}, []int64{1, 2, 3, 6, 7}, []int64{1, 2, 8})
}

func TestTheOldestFilesOfAnArchiveAreDeleted(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	archive.keptFileCount = 2
	for number := range int64(4) {
		addRecord(t, archive, exampleSilence("Office.VPN", atSecond(float64(number)), record.EndedByAnswer), number+1)
		fillNewestFile(t, archive)
	}
	requireArchive(t, archive.directory, []int64{3}, []int64{4})
}

func TestTheOpenSilencesOfAnArchive(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByNothing), 1)
	addRecord(t, archive, exampleSilence("Office.Site", logStart, record.EndedByNothing), 2)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByAnswer), 3)
	addRecord(t, archive, exampleSilence("Office.VPN", atSecond(60), record.EndedByNothing), 4)
	var got []int64
	for _, silence := range openSilences(t, directory).OpenSilences() {
		got = append(got, silence.RecordNumber)
	}
	if want := []int64{2, 4}; !slices.Equal(got, want) {
		t.Errorf("the silences %v go on, want %v", got, want)
	}
}

// The archive was written by a newer version of Deriba in another format. This version refuses to read it and
// adds its own records to a new file.
func TestAnArchiveOfALaterFormat(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByAnswer), 1)
	line, err := json.Marshal(archiveStart{Format: archiveFormat + 1})
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(archive.newest.path, append(line, '\n'), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ReadSilences(directory, time.Time{})
	if err == nil || !strings.Contains(err.Error(), "a later version of Deriba") {
		t.Errorf("got the error %v, want one about a later version", err)
	}
	archive = openSilences(t, directory)
	addRecord(t, archive, exampleSilence("Office.VPN", atSecond(60), record.EndedByAnswer), 2)
	if filepath.Base(archive.newest.path)[:7] != "000002_" {
		t.Errorf("the archive continued %s", archive.newest.path)
	}
}

func TestAnUnreadableArchiveCanBeContinued(t *testing.T) {
	directory := t.TempDir()
	newest := newNumberedFile(filepath.Join(directory, "silences"), 1, logStart).path
	err := os.MkdirAll(newest, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := OpenSilenceArchive(directory, safefile.Skip)
	if err == nil {
		t.Error("a directory was read as a file")
	}
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByAnswer), 1)
	if filepath.Base(archive.newest.path)[:7] != "000002_" {
		t.Errorf("the archive continued %s", archive.newest.path)
	}
}

func TestTheSilencesAfterAMoment(t *testing.T) {
	directory := t.TempDir()
	history, err := ReadSilences(directory, time.Time{})
	if err != nil || len(history.Silences)+len(history.Networks)+len(history.TargetLists) != 0 {
		t.Fatalf("got %+v and %v before the first measurement", history, err)
	}
	// The record numbers are times in milliseconds, as in a real log.
	add := func(archive *Archive, second float64, record Record) {
		t.Helper()
		addRecord(t, archive, record, atSecond(second).UnixMilli())
	}
	archive := openSilences(t, directory)
	add(archive, 0, NewTargetsRecord(exampleTargets, logStart))
	add(archive, 1, NewNetworkRecord(logStart, exampleNetwork))
	add(archive, 70, exampleSilence("Office.VPN", atSecond(10), record.EndedByNothing))
	add(archive, 71, exampleSilence("Office.Site", atSecond(11), record.EndedByAnswer))
	fillNewestFile(t, archive)
	add(archive, 5000, exampleSilence("Office.Site", atSecond(1400), record.EndedByAnswer))
	fillNewestFile(t, archive)
	add(archive, 9000, exampleSilence("Office.VPN", atSecond(10), record.EndedByAnswer))
	for _, testCase := range []struct {
		since float64
		want  []float64
	}{
		{since: 0, want: []float64{10, 11, 1400}},
		// The second file contains or repeats all records that cover the time after second 71.
		{since: 71, want: []float64{10, 1400}},
		{since: 4999, want: []float64{10, 1400}},
		{since: 5000, want: []float64{10}},
	} {
		history, err := ReadSilences(directory, atSecond(testCase.since))
		if err != nil {
			t.Fatal(err)
		}
		var got []float64
		for _, silence := range history.Silences {
			got = append(got, silence.StartedUnixSeconds-UnixSeconds(logStart))
			if silence.EndedUnixSeconds == nil {
				t.Errorf("after %v seconds: the silence at %v has no end", testCase.since, silence.StartedUnixSeconds)
			}
		}
		if !slices.Equal(got, testCase.want) || len(history.Networks) != 1 || len(history.TargetLists) != 1 {
			t.Errorf("after %v seconds: got silences at %v, %d networks and %d lists of targets, want silences at %v and one of each",
				testCase.since, got, len(history.Networks), len(history.TargetLists), testCase.want)
		}
	}
}

func TestTheCircumstancesAfterAMoment(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	add := func(second float64, record Record) {
		t.Helper()
		addRecord(t, archive, record, atSecond(second).UnixMilli())
	}
	otherNetwork := exampleNetwork
	otherNetwork.Description = "IPv4 through en7"
	add(0, NewTargetsRecord(exampleTargets, atSecond(0)))
	add(1, NewNetworkRecord(atSecond(1), exampleNetwork))
	add(70, exampleSilence("Office.VPN", atSecond(10), record.EndedByAnswer))
	add(80, NewNetworkRecord(atSecond(80), otherNetwork))
	fillNewestFile(t, archive)
	add(5000, NewTargetsRecord(exampleTargets[:1], atSecond(5000)))
	for _, testCase := range []struct {
		since        float64
		wantNetworks []float64
		wantLists    []float64
	}{
		{since: 0, wantNetworks: []float64{1, 80}, wantLists: []float64{0, 5000}},
		{since: 4999, wantNetworks: []float64{80}, wantLists: []float64{0, 5000}},
	} {
		circumstances, err := ReadCircumstances(directory, atSecond(testCase.since))
		if err != nil {
			t.Fatal(err)
		}
		var networks, lists []float64
		for _, network := range circumstances.Networks {
			networks = append(networks, network.UnixSeconds-UnixSeconds(logStart))
		}
		for _, list := range circumstances.TargetLists {
			lists = append(lists, list.UnixSeconds-UnixSeconds(logStart))
		}
		if !slices.Equal(networks, testCase.wantNetworks) || !slices.Equal(lists, testCase.wantLists) {
			t.Errorf("after %v seconds: got networks at %v and lists at %v, want %v and %v",
				testCase.since, networks, lists, testCase.wantNetworks, testCase.wantLists)
		}
	}
}

func TestAHistoryGetsLaterRecords(t *testing.T) {
	var history SilenceHistory
	history.Add(
		NewNetworkRecord(logStart, exampleNetwork),
		exampleSilence("Office.VPN", atSecond(10), record.EndedByNothing),
		exampleSilence("Office.Site", atSecond(11), record.EndedByAnswer),
	)
	history.Add(
		exampleSilence("Office.VPN", atSecond(10), record.EndedByAnswer),
		exampleSilence("Office.Site", atSecond(80), record.EndedByNothing),
		NewNetworkRecord(atSecond(90), DescribeNetwork(sampler.Network{})),
		NewNetworkRecord(atSecond(95), exampleNetwork),
		NewPauseRecord(record.Pause{StartedAt: atSecond(100), EndedAt: atSecond(200), Cause: sampler.PausedBySleep}),
	)
	if len(history.Silences) != 3 || history.Silences[0].EndedUnixSeconds == nil || history.Silences[2].EndedUnixSeconds != nil {
		t.Errorf("got the silences %+v, want the end of the first one and a new one", history.Silences)
	}
	if len(history.Networks) != 2 || history.Networks[1].UnixSeconds != UnixSeconds(atSecond(95)) {
		t.Errorf("got the networks %+v, want the two with a connection", history.Networks)
	}
}

func exampleRoute(targetIdentifier string, addresses ...string) *RouteRecord {
	destinationHopNumber := len(addresses) + 1
	route := Route{DestinationHopNumber: &destinationHopNumber}
	for index, address := range addresses {
		route.Hops = append(route.Hops, RouteHop{HopNumber: index + 1, Addresses: []string{address}})
	}
	return NewRouteRecord(logStart, targetIdentifier, route)
}

func requireRoutes(t *testing.T, directory string, targetIdentifier string, want ...int64) {
	t.Helper()
	routes, err := ReadRoutes(directory, targetIdentifier, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, route := range routes {
		got = append(got, route.RecordNumber)
	}
	if !slices.Equal(got, want) {
		t.Errorf("the routes to %s have the numbers %v, want %v", targetIdentifier, got, want)
	}
}

func TestTheRoutesOfEachTarget(t *testing.T) {
	directory := t.TempDir()
	requireRoutes(t, directory, "Office.VPN")
	archive, err := OpenRouteArchive(directory, safefile.Skip)
	if err != nil {
		t.Fatal(err)
	}
	addRecord(t, archive, exampleRoute("Office.VPN", "192.168.1.1", "10.0.0.1"), 1)
	addRecord(t, archive, exampleRoute("Office.Site", "192.168.1.1"), 2)
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByAnswer), 3)
	addRecord(t, archive, exampleRoute("Office.VPN", "192.168.1.1", "10.0.0.1"), 4)
	addRecord(t, archive, exampleRoute("Office.VPN", "192.168.1.1", "10.0.0.2"), 5)
	requireRoutes(t, directory, "Office.VPN", 1, 5)
	requireRoutes(t, directory, "Office.Site", 2)

	// The next file begins with the latest route to each target.
	fillNewestFile(t, archive)
	addRecord(t, archive, exampleRoute("Office.VPN", "192.168.1.1"), 6)
	requireArchive(t, archive.directory, []int64{1, 2, 5}, []int64{2, 5, 6})
	requireRoutes(t, directory, "Office.VPN", 1, 5, 6)
	requireRoutes(t, directory, "Office.Site", 2)
}

// The clock was fast when the route was recorded. After the correction, the same route follows with an earlier
// time.
func TestACorrectedRouteIsArchivedOnce(t *testing.T) {
	directory := t.TempDir()
	archive, err := OpenRouteArchive(directory, safefile.Skip)
	if err != nil {
		t.Fatal(err)
	}
	routeSince := func(second float64) *RouteRecord {
		route := exampleRoute("Office.VPN", "192.168.1.1")
		route.UnixSeconds = UnixSeconds(atSecond(second))
		return route
	}
	addRecord(t, archive, routeSince(7200), 1)
	addRecord(t, archive, routeSince(60), 2)
	addRecord(t, archive, routeSince(60), 3)
	addRecord(t, archive, routeSince(120), 4)
	requireRoutes(t, directory, "Office.VPN", 1, 2)
}

// The computer changed to the network of the office while the clock was two hours fast. After the correction, it
// changed to the network of a hotel.
func TestTheNetworksAreInOrderAfterACorrectionOfTheClock(t *testing.T) {
	directory := t.TempDir()
	archive := openSilences(t, directory)
	office, hotel := exampleNetwork, exampleNetwork
	office.Description, hotel.Description = "office", "hotel"
	for index, record := range []Record{
		NewTargetsRecord(exampleTargets, atSecond(0)),
		NewNetworkRecord(atSecond(0), exampleNetwork),
		NewTargetsRecord(exampleTargets[:1], atSecond(7190)),
		NewNetworkRecord(atSecond(7200), office),
		NewClockSetBackRecord(record.ClockSetBack{From: atSecond(7320), To: atSecond(120)}),
		NewNetworkRecord(atSecond(300), hotel),
	} {
		addRecord(t, archive, record, int64(index+1))
	}
	requireTimes := func(networks []*NetworkRecord, lists []*TargetsRecord) {
		t.Helper()
		var got []float64
		for _, network := range networks {
			got = append(got, network.UnixSeconds-UnixSeconds(logStart))
		}
		for _, list := range lists {
			got = append(got, list.UnixSeconds-UnixSeconds(logStart))
		}
		if !slices.Equal(got, []float64{0, 120, 300, 0, 120}) {
			t.Errorf("the networks and lists begin at %v", got)
		}
	}
	history, err := ReadSilences(directory, logStart)
	if err != nil {
		t.Fatal(err)
	}
	requireTimes(history.Networks, history.TargetLists)
	circumstances, err := ReadCircumstances(directory, logStart)
	if err != nil {
		t.Fatal(err)
	}
	requireTimes(circumstances.Networks, circumstances.TargetLists)
}

// The recorder runs for months, so an archive must not keep the content of its files in memory.
func TestAnArchiveCopiesItsLines(t *testing.T) {
	directory := t.TempDir()
	addRecord(t, openSilences(t, directory), exampleSilence("Office.VPN", logStart, record.EndedByNothing), 1)
	for _, archived := range openSilences(t, directory).latest {
		if surplus := cap(archived.line) - len(archived.line); surplus > 100 {
			t.Errorf("a line keeps %d bytes that follow it", surplus)
		}
	}
}

func TestAnArchiveWaitsForTheDisk(t *testing.T) {
	directory := t.TempDir()
	var synced []string
	refusal := error(nil)
	archive, err := OpenSilenceArchive(directory, func(file *os.File) error {
		name, _, _ := strings.Cut(filepath.Base(file.Name()), "_file_")
		synced = append(synced, name)
		return refusal
	})
	if err != nil {
		t.Fatal(err)
	}
	addRecord(t, archive, exampleSilence("Office.VPN", logStart, record.EndedByAnswer), logStart.UnixMilli())
	addRecord(t, archive, exampleSilence("Office.VPN", atSecond(60), record.EndedByAnswer), atSecond(1).UnixMilli())
	refusal = errors.New("the disk is broken")
	if !errors.Is(archive.Sync(), refusal) {
		t.Error("the archive does not report a refused sync")
	}
	refusal = nil
	for range 2 {
		err = archive.Sync()
		if err != nil {
			t.Fatal(err)
		}
	}
	newest := "000001_2026-03-02T07.jsonl"
	if want := []string{"unfinished", "silences", newest, newest}; !slices.Equal(synced, want) {
		t.Errorf("got the syncs %q, want %q", synced, want)
	}
}
