package main

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"deriba/internal/history"
)

func decodeReport(t *testing.T, r cliResult) reportDocument {
	t.Helper()
	requireSuccess(t, r)
	var document reportDocument
	err := json.Unmarshal([]byte(r.stdout), &document)
	if err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	return document
}

func TestReportSummarizesEachTarget(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, 0, 180), "report")
	requireSuccess(t, r)
	date := noon.Format(time.DateOnly)
	want := date + " 12:00 to " + date + ` 15:00 UTC, sorted by packet loss and then by median (highest first)

target               probe  pings  loss %  median  jitter  fastest  slowest   measured
Internet.Quad9       ICMP    1980     6.1    24.0    6.36     20.0     30.0  2.8 hours
Internet.Cloudflare  ICMP    1980     4.5    12.0   0.000     12.0     12.0  2.8 hours

The round-trip times are in milliseconds, as is the jitter, the mean difference between two
consecutive round-trip times. The measured time excludes the periods in which the computer was
asleep or the recorder was not running.
The lost pings include those that could not leave the computer, for example because it was not
connected to a network.
`
	if r.stdout != want {
		t.Errorf("got the report\n%s\nwant\n%s", r.stdout, want)
	}
}

func TestReportAsJSON(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	window := minutesAfter(noon, 0, 180)
	r := runInWindow(t, home, window, "report", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba report`", 0)
	document := decodeReport(t, r)
	if document.WindowStartUnixSeconds != window.start.Unix() || document.WindowEndUnixSeconds != window.end.Unix() || len(document.Targets) != 2 {
		t.Fatalf("got %+v, want two targets from %v to %v", document, window.start, window.end)
	}
	quad9 := document.Targets[0]
	if quad9.TargetIdentifier != "Internet.Quad9" || quad9.ProbeName != "ICMP" || quad9.Host != "192.0.2.9" || *quad9.IPVersion != 4 {
		t.Errorf("got the target %+v, want Internet.Quad9", quad9)
	}
	if quad9.Sent != 1860 || quad9.Lost != 0 || quad9.NotSent != 120 || quad9.MeasuredSeconds != 9900 || *quad9.Reason != "no_route" {
		t.Errorf("got %+v, want 1860 sent pings and 120 others in 165 minutes", quad9)
	}
	if path := history.NewStore(dataDirectoryIn(home), nil).TargetPath("Internet.Quad9"); quad9.DataFilePath != path || quad9.Problem != "" {
		t.Errorf("got the file %s with the problem %q, want %s", quad9.DataFilePath, quad9.Problem, path)
	}
	if quad9.MeasuredSinceUnixSeconds != nil {
		t.Errorf("the measurement began at %d, want null for a target that was measured from the start", *quad9.MeasuredSinceUnixSeconds)
	}
}

// One target loses a single ping in the hour, and another one responds to a single ping. The table must not
// round these values to 0% and 100%.
func TestReportDistinguishesALowLossFromNone(t *testing.T) {
	noon := noonOfYesterday(t)
	computer := testComputer{
		start: noon,
		end:   noon.Add(65 * time.Minute),
		targets: []testTarget{
			{identifier: "Internet.None", host: "192.0.2.1", ping: answersAfter(14)},
			{identifier: "Internet.One", host: "192.0.2.2", ping: answersAfter(14).silentIn(minutesAfter(noon, 20, 20.01))},
			{identifier: "Internet.AllButOne", host: "192.0.2.3", ping: answersAfter(14).silentIn(minutesAfter(noon, 0.01, 65))},
		},
	}
	r := runInWindow(t, computer.install(t), minutesAfter(noon, 0, 60), "report", "--sort", "name")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "Internet.None", "ICMP", "3600", "0.0", "14.0", "0.000", "14.0", "14.0", "1 hour")
	requireRow(t, r.stdout, "Internet.One", "ICMP", "3600", "<0.1", "14.0", "0.000", "14.0", "14.0", "1 hour")
	requireRow(t, r.stdout, "Internet.AllButOne", "ICMP", "3600", ">99.9", "14.0", "-", "14.0", "14.0", "1 hour")
}

func TestReportSortsTheTargets(t *testing.T) {
	cases := []struct {
		order string
		want  string
	}{
		{order: "worst", want: "Unmeasured Lossy Slow Fast"},
		{order: "name", want: "Fast Lossy Slow Unmeasured"},
		{order: "median", want: "Slow Fast Lossy Unmeasured"},
		{order: "loss", want: "Lossy Fast Slow Unmeasured"},
		{order: "jitter", want: "Lossy Slow Fast Unmeasured"},
	}
	for _, testCase := range cases {
		var lines []reportLine
		err := json.Unmarshal([]byte(`[
			{"target_identifier": "Fast", "loss_percent": 1, "median_milliseconds": 10, "jitter_milliseconds": 1},
			{"target_identifier": "Lossy", "loss_percent": 5, "median_milliseconds": 5, "jitter_milliseconds": 3},
			{"target_identifier": "Slow", "loss_percent": 1, "median_milliseconds": 20, "jitter_milliseconds": 2},
			{"target_identifier": "Unmeasured"}
		]`), &lines)
		if err != nil {
			t.Fatal(err)
		}
		order, isKnown := findReportSortOrder(testCase.order)
		if !isKnown {
			t.Fatalf("the order %s is unknown", testCase.order)
		}
		sort.SliceStable(lines, func(i, j int) bool {
			return order.less(lines[i], lines[j])
		})
		var identifiers []string
		for _, line := range lines {
			identifiers = append(identifiers, line.TargetIdentifier)
		}
		if got := strings.Join(identifiers, " "); got != testCase.want {
			t.Errorf("--sort %s: got %s, want %s", testCase.order, got, testCase.want)
		}
	}
}

// The report lists targets that have never been measured separately from targets whose file is damaged.
func TestReportNamesTheTargetsOutsideOfTheTable(t *testing.T) {
	noon := noonOfYesterday(t)
	computer := computerWithLosses(noon)
	computer.targets = append(computer.targets,
		testTarget{
			identifier: "Internet.Damaged",
			host:       "192.0.2.2",
			interval:   5 * time.Second,
			ping:       answersAfter(20),
		})
	home := computer.install(t)
	writeConfig(t, home, computer.configuration()+"\n++ Fresh\nhost = 192.0.2.3\n")
	damagedPath := history.NewStore(dataDirectoryIn(home), nil).TargetPath("Internet.Damaged")
	damageHistory(t, damagedPath)
	window := minutesAfter(noon, 0, 180)
	r := runInWindow(t, home, window, "report")
	requireSuccess(t, r)
	damage := "Deriba cannot use the file " + damagedPath + " with stored measurements, because its header cannot be read: EOF. " +
		"Deriba has not changed the file. If you move the file to another folder, the recorder creates a new one"
	requireContains(t, r.stdout,
		"\nResults for Internet.Fresh are not available yet. Run `deriba start` to start the recorder, which\nmeasures your connection in the background.\n",
		"\nInternet.Damaged: "+damage+".\n")
	if strings.Count(r.stdout, "Internet.Fresh") != 1 || strings.Count(r.stdout, "Internet.Damaged") != 2 {
		t.Errorf("the targets also have a row in the table:\n%s", r.stdout)
	}

	r = runInWindow(t, home, window, "report", "--sort", "name", "--json")
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba report`", 0)
	document := decodeReport(t, r)
	damaged, fresh := document.Targets[1], document.Targets[2]
	if damaged.TargetIdentifier != "Internet.Damaged" || damaged.Problem != damage || damaged.LossPercent != nil {
		t.Errorf("got %+v, want the problem of the damaged file", damaged)
	}
	if fresh.TargetIdentifier != "Internet.Fresh" || fresh.Problem != "Internet.Fresh has not been measured yet" || fresh.LossPercent != nil {
		t.Errorf("got %+v, want the problem of a new target", fresh)
	}
}

func TestReportNamesTheTargetsThatAreNewInTheWindow(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, -60, 180), "report")
	requireSuccess(t, r)
	start := noon.Format(time.DateOnly) + " 12:00"
	requireContains(t, withoutLineBreaks(r.stdout),
		"The recorder began to measure Internet.Quad9 at "+start+" and Internet.Cloudflare at "+start+", after the start of this time window.")
	document := decodeReport(t, runInWindow(t, home, minutesAfter(noon, -60, 180), "report", "--json"))
	for _, target := range document.Targets {
		if target.MeasuredSinceUnixSeconds == nil || *target.MeasuredSinceUnixSeconds != noon.Unix() {
			t.Errorf("the measurement of %s began at %v, want %d", target.TargetIdentifier, target.MeasuredSinceUnixSeconds, noon.Unix())
		}
	}
}

// A target without pings in the window remains in the table, because its file is intact.
func TestReportOfATimeWithoutMeasurements(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, 30, 45), "report")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "Internet.Quad9", "ICMP", "0", "-", "-", "-", "-", "-", "0 seconds")
	document := decodeReport(t, runInWindow(t, home, minutesAfter(noon, 30, 45), "report", "--json"))
	quad9 := document.Targets[1]
	if quad9.Sent != 0 || quad9.LossPercent != nil || quad9.MedianMilliseconds != nil || quad9.Problem != "" {
		t.Errorf("got %+v, want unknown values without a problem", quad9)
	}
}

// Deriba stores minutes for 90 days and hours for five years.
func TestReportSummarizesHoursWhenTheMinutesAreNotKeptAnymore(t *testing.T) {
	longAgo := noonOfYesterday(t).AddDate(0, 0, -100)
	home := computerWithLosses(longAgo).install(t)
	r := runInWindow(t, home, minutesAfter(longAgo, 0, 180), "report")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "Internet.Cloudflare", "ICMP", "1980", "4.5", "12.0", "0.000", "12.0", "12.0", "2.8 hours")
}

// A new configuration can contain sections without hosts.
func TestReportOfAConfigurationWithoutMeasuredTargets(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, "*** Targets ***\nprobe = TCPPing\n+ Group\ntitle = hosts follow later\n")
	r := runCLI(t, home, "report")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "The configuration file does not contain any targets, which are the servers and routers that Deriba measures. "+
		"Add a target by setting `host` in a section below *** Targets ***.")

	r = runCLI(t, home, "report", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"ip_versions": []`, `"targets": []`)
}
