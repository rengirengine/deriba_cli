package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func decodeExport(t *testing.T, r cliResult) seriesDocument {
	t.Helper()
	requireSuccess(t, r)
	var document seriesDocument
	decodeDocument(t, r, &document)
	return document
}

// textOfDrawing returns the text of an SVG chart without the tags.
func textOfDrawing(drawing string) string {
	return withoutLineBreaks(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(drawing, ""))
}

func TestExportWritesTheRowsOfTheWindowAsJSON(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	window := minutesAfter(noon, -60, 180)
	r := runInWindow(t, home, window, "export", "Quad9", "--format", "json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba export`", 0)
	document := decodeExport(t, r)
	if document.TargetIdentifier != "Internet.Quad9" || document.Host != "192.0.2.9" || document.HopNumber != nil || len(document.HopAddresses) > 0 {
		t.Errorf("the document describes %s, %s and the hop %v, want the target", document.TargetIdentifier, document.Host, document.HopNumber)
	}
	if document.StartUnixSeconds != window.start.Unix() || document.EndUnixSeconds != window.end.Unix() || document.ResolutionSeconds != 60 {
		t.Errorf("the rows are from %d to %d and %d seconds long", document.StartUnixSeconds, document.EndUnixSeconds, document.ResolutionSeconds)
	}
	if document.MeasuredSinceUnixSeconds == nil || *document.MeasuredSinceUnixSeconds != noon.Unix() {
		t.Errorf("the measurement began at %v, want %d", document.MeasuredSinceUnixSeconds, noon.Unix())
	}
	if len(document.Rows) != 240 {
		t.Fatalf("got %d rows, want one for each of the 240 minutes", len(document.Rows))
	}

	// This window begins after the start of the measurements.
	document = decodeExport(t, runInWindow(t, home, minutesAfter(noon, 60, 180), "export", "Quad9", "--format", "json"))
	if document.MeasuredSinceUnixSeconds != nil {
		t.Errorf("the measurement began at %d, want null", *document.MeasuredSinceUnixSeconds)
	}
}

// In rows without measurements, unknown values are null in JSON and empty cells in CSV.
func TestExportedRowsAsJSONAndAsCSV(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	cases := []struct {
		name     string
		target   string
		minute   float64
		wantJSON string
		wantCSV  string
	}{
		{
			name:   "a minute with answers",
			target: "Quad9",
			minute: 60,
			wantJSON: `"address":"192.0.2.9","sent":12,"lost":0,"not_sent":0,"measured_seconds":60,"loss_percent":0,"reason":null,` +
				`"median_milliseconds":24,"jitter_milliseconds":6.364,"fastest_milliseconds":20,"slowest_milliseconds":30,` +
				`"distribution_milliseconds":[20,20,20,20,20,20,20,24,24,24,24,24,24,30,30,30,30,30,30,30]}`,
			wantCSV: "192.0.2.9,12,0,0,60,0,,24,6.364,20,30,20,20,20,20,20,20,20,24,24,24,24,24,24,30,30,30,30,30,30,30",
		},
		{
			name:   "a minute that lost a quarter of its pings",
			target: "Cloudflare",
			minute: 60,
			wantJSON: `"address":"192.0.2.1","sent":12,"lost":3,"not_sent":0,"measured_seconds":60,"loss_percent":25,"reason":"no_answer",` +
				`"median_milliseconds":12,"jitter_milliseconds":0,"fastest_milliseconds":12,"slowest_milliseconds":12,` +
				`"distribution_milliseconds":[12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12]}`,
			wantCSV: "192.0.2.1,12,3,0,60,25,no_answer,12,0,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12,12",
		},
		{
			name:   "a minute without answers",
			target: "Cloudflare",
			minute: 120,
			wantJSON: `"address":"192.0.2.1","sent":12,"lost":12,"not_sent":0,"measured_seconds":60,"loss_percent":100,"reason":"no_answer",` +
				`"median_milliseconds":null,"jitter_milliseconds":null,"fastest_milliseconds":null,"slowest_milliseconds":null,` +
				`"distribution_milliseconds":[]}`,
			wantCSV: "192.0.2.1,12,12,0,60,100,no_answer" + strings.Repeat(",", 24),
		},
		{
			name:   "a minute whose pings could not leave the computer",
			target: "Quad9",
			minute: 90,
			wantJSON: `"address":"192.0.2.9","sent":0,"lost":0,"not_sent":12,"measured_seconds":60,"loss_percent":100,"reason":"no_route",` +
				`"median_milliseconds":null,"jitter_milliseconds":null,"fastest_milliseconds":null,"slowest_milliseconds":null,` +
				`"distribution_milliseconds":[]}`,
			wantCSV: "192.0.2.9,0,0,12,60,100,no_route" + strings.Repeat(",", 24),
		},
		{
			name:   "a minute in which the computer slept",
			target: "Quad9",
			minute: 30,
			wantJSON: `"address":null,"sent":0,"lost":0,"not_sent":0,"measured_seconds":0,"loss_percent":null,"reason":null,` +
				`"median_milliseconds":null,"jitter_milliseconds":null,"fastest_milliseconds":null,"slowest_milliseconds":null,` +
				`"distribution_milliseconds":[]}`,
			wantCSV: ",0,0,0,0" + strings.Repeat(",", 26),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			window := minutesAfter(noon, testCase.minute, testCase.minute+1)
			r := runInWindow(t, home, window, "export", testCase.target, "--format", "json")
			requireSuccess(t, r)
			var document struct {
				Rows []json.RawMessage `json:"rows"`
			}
			decodeDocument(t, r, &document)
			if len(document.Rows) != 1 {
				t.Fatalf("got %d rows, want one", len(document.Rows))
			}
			var row bytes.Buffer
			err := json.Compact(&row, document.Rows[0])
			if err != nil {
				t.Fatal(err)
			}
			end := window.end.Format(time.RFC3339)
			_, values, _ := strings.Cut(row.String(), `"end_time_iso8601":"`+end+`",`)
			if values != testCase.wantJSON {
				t.Errorf("got the row %s, want the values %s", row.String(), testCase.wantJSON)
			}

			r = runInWindow(t, home, window, "export", testCase.target, "--format", "csv")
			requireSuccess(t, r)
			_, cells, _ := strings.Cut(r.stdout, ","+end+",")
			if cells != testCase.wantCSV+"\n" {
				t.Errorf("got the CSV file %q, want the values %q", r.stdout, testCase.wantCSV)
			}
		})
	}
}

func TestTheColumnsOfACSVFileHaveTheNamesOfTheFields(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	window := minutesAfter(noon, 0, 1)
	r := runInWindow(t, home, window, "export", "Quad9", "--format", "json")
	requireSuccess(t, r)
	_, rows, _ := strings.Cut(r.stdout, `"rows": [`)
	rows, _, _ = strings.Cut(rows, "}")
	var want []string
	for _, match := range regexp.MustCompile(`"(\w+)":`).FindAllStringSubmatch(rows, -1) {
		want = append(want, match[1])
	}
	r = runInWindow(t, home, window, "export", "Quad9", "--format", "csv")
	requireSuccess(t, r)
	header, _, _ := strings.Cut(r.stdout, "\n")
	columns := strings.Split(header, ",")
	if len(columns) != len(want)-1+20 || !slices.Equal(columns[:len(want)-1], want[:len(want)-1]) {
		t.Fatalf("got the columns %q, want those of the fields %q", columns, want)
	}
	if columns[len(want)-1] != "distribution_1_milliseconds" || columns[len(columns)-1] != "distribution_20_milliseconds" {
		t.Errorf("got the columns %q, want 20 of them for the distribution", columns)
	}
}

func TestExportLengthensTheRowsOfALongWindow(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	cases := []struct {
		name           string
		windowHours    float64
		wantResolution int64
		wantRowCount   int
	}{
		{name: "ten hours", windowHours: 10, wantResolution: 60, wantRowCount: 600},
		{name: "a day", windowHours: 24, wantResolution: 120, wantRowCount: 720},
		{name: "ten days", windowHours: 240, wantResolution: 900, wantRowCount: 960},
	}
	for _, testCase := range cases {
		window := minutesAfter(noon, 180-60*testCase.windowHours, 180)
		document := decodeExport(t, runInWindow(t, home, window, "export", "Quad9", "--format", "json"))
		if document.ResolutionSeconds != testCase.wantResolution || len(document.Rows) != testCase.wantRowCount {
			t.Errorf("%s: got %d rows of %d seconds, want %d rows of %d seconds",
				testCase.name, len(document.Rows), document.ResolutionSeconds, testCase.wantRowCount, testCase.wantResolution)
		}
	}
}

// The history contains minutes for 90 days and hours for five years.
func TestExportWritesHoursWhenTheMinutesAreNotKeptAnymore(t *testing.T) {
	longAgo := noonOfYesterday(t).AddDate(0, 0, -100)
	home := computerWithLosses(longAgo).install(t)
	document := decodeExport(t, runInWindow(t, home, minutesAfter(longAgo, 0, 240), "export", "Cloudflare", "--format", "json"))
	var sent, lost []int
	for _, row := range document.Rows {
		sent = append(sent, row.Sent)
		lost = append(lost, row.Lost)
	}
	if document.ResolutionSeconds != 3600 || !slices.Equal(sent, []int{540, 720, 720, 0}) || !slices.Equal(lost, []int{0, 18, 72, 0}) {
		t.Errorf("got rows of %d seconds with %v pings, of which %v were lost", document.ResolutionSeconds, sent, lost)
	}
}

func TestExportWritesTheFormatOfTheFileName(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	path := filepath.Join(home, "quad9.svg")
	r := runInWindow(t, home, minutesAfter(noon, -1260, 180), "export", "Quad9", "--output", path)
	requireSuccess(t, r)
	// A chart has at most 400 rows, so each of its rows covers more time than in the other formats.
	if want := "Deriba saved 360 rows in the SVG file " + path + ".\n"; r.stdout != "" || r.stderr != want {
		t.Errorf("got the output %q and %q, want %q", r.stdout, r.stderr, want)
	}
	drawing, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(drawing, []byte("<svg")) {
		t.Fatalf("the file begins with %.60q", drawing)
	}
	requireContains(t, textOfDrawing(string(drawing)), "Internet.Quad9 Round-trip times to 192.0.2.9 in ms,", "Deriba measures this target every ")
}

func TestExportWritesTheMeasurementsOfAHop(t *testing.T) {
	noon := noonOfYesterday(t)
	hour := minutesAfter(noon, 0, 60)
	home := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8)},
	).install(t)
	r := runInWindow(t, home, hour, "export", "Cloudflare", "--hop", "2", "--format", "json")
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba export`", 0)
	document := decodeExport(t, r)
	if document.HopNumber == nil || *document.HopNumber != 2 || !slices.Equal(document.HopAddresses, []string{"198.51.100.1"}) {
		t.Errorf("got the hop %v with the addresses %v, want the second one", document.HopNumber, document.HopAddresses)
	}
	if document.TargetIdentifier != "Internet.Cloudflare" || document.Host != "192.0.2.1" {
		t.Errorf("got the target %s with the host %s", document.TargetIdentifier, document.Host)
	}
	if median := document.Rows[0].MedianMilliseconds; median == nil || *median != 8 {
		t.Errorf("got the median %v, want 8 ms", median)
	}
	r = runInWindow(t, home, hour, "export", "Cloudflare", "--hop", "2", "--format", "svg")
	requireSuccess(t, r)
	requireContains(t, textOfDrawing(r.stdout), "Internet.Cloudflare, router at hop 2 Round-trip times to 198.51.100.1 in ms,", "Deriba measures this router every 5 seconds with the probe Traceroute.")
}

func TestExportRequiresAFormat(t *testing.T) {
	home := t.TempDir()
	r := runCLI(t, home, "export", "Quad9", "--output", "quad9.txt")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "the format of the export is missing. Add --format csv, --format json or --format svg, or use an --output file whose name ends in ") {
		t.Errorf("export without a format: %+v", r)
	}
	r = runCLI(t, home, "export", "Quad9", "--format", "xml")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "--format must be csv, json or svg") {
		t.Errorf("export with an unknown format: %+v", r)
	}
}
