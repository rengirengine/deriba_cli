package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/config"
	"deriba/internal/diagnosis"
	"deriba/internal/history"
	"deriba/internal/link"
)

// changedHost is a home directory in which the host of the target Internet.Server was changed. The computer
// measured the wrong host for 61 minutes from noon on, and then the right one until 14:00.
type changedHost struct {
	home      string
	noon      time.Time
	changedAt time.Time
	wrong     testComputer
	right     testComputer
}

// installChangedHost records both measurements. The wrong host responded slowly for ten minutes and then lost
// all pings.
func installChangedHost(t *testing.T) changedHost {
	t.Helper()
	noon := noonOfYesterday(t)
	changedAt := noon.Add(61 * time.Minute)
	computer := func(start time.Time, end time.Time, host string, ping testPing) testComputer {
		return testComputer{
			start:    start,
			end:      end,
			targets:  []testTarget{{identifier: "Internet.Server", host: host, interval: 5 * time.Second, ping: ping}},
			readLink: func(time.Time) link.Sample { return link.Sample{InterfaceName: "en0"} },
		}
	}
	changed := changedHost{
		noon:      noon,
		changedAt: changedAt,
		wrong:     computer(noon, changedAt, "192.0.2.99", answersAfter(80).silentIn(minutesAfter(noon, 10, 61))),
		right:     computer(changedAt, noon.Add(2*time.Hour), "192.0.2.1", answersAfter(14)),
	}
	changed.home = changed.wrong.install(t)
	changed.right.record(t, dataDirectoryIn(changed.home))
	writeConfig(t, changed.home, changed.right.configuration())
	return changed
}

func TestReportBeginsAtTheChangeOfTheHost(t *testing.T) {
	changed := installChangedHost(t)
	report := func(window testPeriod) (reportLine, string) {
		t.Helper()
		r := runInWindow(t, changed.home, window, "report")
		requireSuccess(t, r)
		return decodeReport(t, runInWindow(t, changed.home, window, "report", "--json")).Targets[0], withoutLineBreaks(r.stdout)
	}
	const changeNote = "The host, the probe or a setting changed for Internet.Server at "
	const otherWayNote = "In this time window, the recorder measured Internet.Server (192.0.2.99 with the probe ICMP) " +
		"with a host, a probe or a setting that differs from your current configuration."

	line, text := report(minutesAfter(changed.noon, 0, 120))
	if line.Host != "192.0.2.1" || line.Sent != 59*12 || line.Lost != 0 || *line.MedianMilliseconds != 14 {
		t.Errorf("got %+v, want only the pings to the right host", line)
	}
	if line.MeasuredSinceUnixSeconds == nil || *line.MeasuredSinceUnixSeconds != changed.changedAt.Unix() {
		t.Errorf("the measurement began at %v, want the time of the change", line.MeasuredSinceUnixSeconds)
	}
	requireContains(t, text, changeNote+changed.changedAt.Format("2006-01-02 15:04")+". "+
		"Deriba omits the earlier measurements, because they are not comparable with the later ones.")
	if strings.Contains(text, "The recorder began to measure") || strings.Contains(text, otherWayNote) {
		t.Errorf("the report has the note of another case:\n%s", text)
	}

	line, text = report(minutesAfter(changed.noon, 5, 61))
	if line.Host != "192.0.2.99" || line.ProbeName != "ICMP" || line.Sent != 56*12 || line.Lost != 51*12 || line.MeasuredSinceUnixSeconds != nil {
		t.Errorf("got %+v before the change, want the pings to the wrong host", line)
	}
	requireContains(t, text, otherWayNote)
	if strings.Contains(text, changeNote) {
		t.Errorf("the change is after the window:\n%s", text)
	}

	line, text = report(minutesAfter(changed.noon, 61, 120))
	if line.Sent != 59*12 || line.MeasuredSinceUnixSeconds != nil || strings.Contains(text, changeNote) || strings.Contains(text, otherWayNote) {
		t.Errorf("got %+v after the change, want the whole window without a note:\n%s", line, text)
	}
}

func TestDiagnoseCountsThePingsToOneHost(t *testing.T) {
	changed := installChangedHost(t)
	diagnose := func(window testPeriod) analysis.DiagnoseDocument {
		t.Helper()
		var document analysis.DiagnoseDocument
		decodeDocument(t, runInWindow(t, changed.home, window, "diagnose", "--json"), &document)
		return document
	}
	document := diagnose(minutesAfter(changed.noon, 0, 120))
	target := document.Targets[0]
	if target.Host != "192.0.2.1" || target.Sent != 59*12 || target.Lost != 0 || *target.MedianMilliseconds != 14 {
		t.Errorf("got %+v, want only the pings to the right host", target)
	}
	requireContains(t, strings.Join(document.Observations, " "), "The host, the probe or a setting changed for Internet.Server at ")

	document = diagnose(minutesAfter(changed.noon, 0, 10))
	target = document.Targets[0]
	if target.Host != "192.0.2.99" || target.Sent != 10*12 || document.Location != diagnosis.LocationOK {
		t.Errorf("got %s for %+v, want the earlier host", document.Location, target)
	}
	requireContains(t, strings.Join(document.Observations, " "), "the recorder measured Internet.Server (192.0.2.99 with the probe ICMP) with a host, ")
}

// The minutes of this window have already been deleted, and the window does not contain a complete hour.
func TestAWindowOfWhichOnlyTheHoursAreKept(t *testing.T) {
	computer := computerAtHome(noonOfYesterday(t).Add(-history.KeptMinutes - 24*time.Hour))
	computer.end = computer.start.Add(2 * time.Hour)
	home := computer.install(t)
	const reason = "this time window is too short, because only the statistics per hour are still stored for this period. Select a time window of at least 2 hours"
	for _, command := range []string{"report", "diagnose"} {
		r := runInWindow(t, home, minutesAfter(computer.start, 10, 50), command, "--json")
		requireSuccess(t, r)
		requireContains(t, r.stdout, `"problem": "`+reason+`"`)
	}
	report := decodeReport(t, runInWindow(t, home, minutesAfter(computer.start, 0, 120), "report", "--json"))
	if line := report.Targets[0]; line.Sent == 0 || line.Problem != "" {
		t.Errorf("got %+v for two complete hours", line)
	}
}

func TestTheReportForTheProviderNamesEachMeasuredHost(t *testing.T) {
	changed := installChangedHost(t)
	configuration := &config.Configuration{General: config.General{DataDirectory: dataDirectoryIn(changed.home)}}
	ways, err := readMeasurementWays(configuration, changed.noon)
	if err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		window testPeriod
		want   []string
	}{
		{minutesAfter(changed.noon, 0, 120), []string{
			"192.0.2.1 (ICMP echo requests at intervals of 5 seconds)", "192.0.2.99 (ICMP echo requests at intervals of 5 seconds)",
		}},
		{minutesAfter(changed.noon, 0, 30), []string{"192.0.2.99 (ICMP echo requests at intervals of 5 seconds)"}},
		{minutesAfter(changed.noon, 70, 120), []string{"192.0.2.1 (ICMP echo requests at intervals of 5 seconds)"}},
	} {
		window := timeWindow{start: testCase.window.start, end: testCase.window.end}
		got := describeMeasuredHosts(ways, window, analysis.OutageTargetDocument{TargetIdentifier: "Internet.Server"})
		if !slices.Equal(got, testCase.want) {
			t.Errorf("got %q, want %q", got, testCase.want)
		}
	}
}

// The recorder measures the previous host until the new configuration is loaded.
func TestReportNamesTheHostThatIsMeasured(t *testing.T) {
	changed := installChangedHost(t)
	computer := changed.right
	computer.targets = slices.Clone(computer.targets)
	computer.targets[0].host = "192.0.2.5"
	writeConfig(t, changed.home, computer.configuration())
	r := runInWindow(t, changed.home, minutesAfter(changed.noon, 90, 120), "report")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "the recorder measured Internet.Server (192.0.2.1 with the probe ICMP) with a host, ")
}

func TestExportLeavesOutTheRowsBeforeTheChangeOfTheHost(t *testing.T) {
	changed := installChangedHost(t)
	window := testPeriod{start: changed.changedAt.Add(-time.Hour), end: changed.changedAt.Add(59 * time.Minute)}
	r := runInWindow(t, changed.home, window, "export", "Server", "--format", "json")
	note := "deriba: note: The host, the probe or a setting changed for Internet.Server at " +
		changed.changedAt.Format("2006-01-02 15:04") + ". " +
		"Deriba omits the earlier measurements, because they are not comparable with the later ones.\n"
	if r.stderr != note {
		t.Errorf("got %q on standard error, want %q", r.stderr, note)
	}
	r.stderr = ""
	document := decodeExport(t, r)
	if len(document.Rows) != 59 || document.StartUnixSeconds != changed.changedAt.Unix() || document.Host != "192.0.2.1" {
		t.Errorf("got %d rows for %s from %d, want one for each minute after the change", len(document.Rows), document.Host, document.StartUnixSeconds)
	}
	if document.MeasuredSinceUnixSeconds == nil || *document.MeasuredSinceUnixSeconds != changed.changedAt.Unix() {
		t.Errorf("the data starts at %v, want the time of the change", document.MeasuredSinceUnixSeconds)
	}
	for _, row := range document.Rows {
		if row.Lost > 0 || *row.MedianMilliseconds != 14 {
			t.Errorf("got the row %+v, want the results of the right host", row)
		}
	}
}

// Each row of this chart covers several minutes. The row that contains the change at 13:01 must be omitted.
func TestShowLeavesOutTheRowWithTheChangeOfTheHost(t *testing.T) {
	changed := installChangedHost(t)
	r := runInWindow(t, changed.home, minutesAfter(changed.noon, 0, 120), "show", "Server", "--width", "10")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "192.0.2.1", "The target responded to all pings during this time window.",
		"The host, the probe or a setting changed for Internet.Server at ")
}

func TestShowNamesTheEarlierHostOfAnEarlierWindow(t *testing.T) {
	changed := installChangedHost(t)
	r := runInWindow(t, changed.home, minutesAfter(changed.noon, 0, 10), "show", "Server")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "192.0.2.99", "The target responded to all pings during this time window.",
		"In this time window, the recorder measured Internet.Server (192.0.2.99 with the probe ICMP) with a host, a probe or a setting that differs from your current configuration.")
}

func TestShowImmediatelyAfterTheChangeOfTheHost(t *testing.T) {
	changed := installChangedHost(t)
	r := runInWindow(t, changed.home, minutesAfter(changed.noon, 0, 61.5), "show", "Server")
	date := changed.changedAt.Format("2006-01-02 15:04")
	want := "deriba: this time window does not contain a complete period of 1 minute after " + date +
		", when the host, the probe or a setting of Internet.Server changed. " +
		"Use `--until " + changed.changedAt.Format("2006-01-02T15:04") + "` to see the measurements before this change\n"
	if r.exitCode != exitFailure || r.stderr != want {
		t.Errorf("got the exit status %d and %q, want %q", r.exitCode, r.stderr, want)
	}
}

// The first route to the right host differs from the route to the wrong one.
func TestHopsBeginsAtTheChangeOfTheHost(t *testing.T) {
	noon := noonOfYesterday(t)
	wrong := computerWithRoute(noon, answersAfter(80).silentIn(minutesAfter(noon, 10, 60)), testRouter{address: "192.168.1.1", ping: answersAfter(4)})
	wrong.targets[0].host = "192.0.2.99"
	home := wrong.install(t)
	right := computerWithRoute(noon.Add(time.Hour), answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8)},
	)
	right.record(t, dataDirectoryIn(home))
	writeConfig(t, home, right.configuration())
	window := minutesAfter(noon, 0, 120)
	r := runInWindow(t, home, window, "hops", "Cloudflare")
	requireSuccess(t, r)
	requireRow(t, r.stdout, "1", "192.168.1.1", "720", "0.0", "2.00", "0.000", "2.00", "2.00", "1 hour")
	requireRow(t, r.stdout, "3", "192.0.2.1 (target)", "720", "0.0", "14.0", "0.000", "14.0", "14.0", "1 hour")
	requireContains(t, withoutLineBreaks(r.stdout), "The host, the probe or a setting changed for Internet.Cloudflare at ")
	if strings.Contains(withoutLineBreaks(r.stdout), "The results begin with") {
		t.Errorf("the change of the host also explains the other route:\n%s", r.stdout)
	}
	document := decodeHops(t, runInWindow(t, home, minutesAfter(noon, 0, 60), "hops", "Cloudflare", "--json"))
	if document.Target.Host != "192.0.2.99" || document.Target.Sent != 720 || document.Hops[0].Sent != 720 {
		t.Errorf("got %+v before the change, want the wrong host", document)
	}
}

// Before the configuration changed, the target was measured over IPv6 and with a longer interval.
func TestTheEarlierWayOfAMeasurement(t *testing.T) {
	changed := installChangedHost(t)
	earlier := changed.wrong
	earlier.targets = []testTarget{{
		identifier: "Internet.Server",
		host:       "2001:db8::99",
		probeType:  "Traceroute6",
		interval:   20 * time.Second,
		ping:       answersAfter(30),
		routers:    []testRouter{{address: "2001:db8::1", ping: answersAfter(2)}},
	}}
	home := earlier.install(t)
	changed.right.record(t, dataDirectoryIn(home))
	writeConfig(t, home, changed.right.configuration())
	line := decodeReport(t, runInWindow(t, home, minutesAfter(changed.noon, 0, 61), "report", "--json")).Targets[0]
	if line.Host != "2001:db8::99" || line.ProbeName != "Traceroute6" || line.IPVersion == nil || *line.IPVersion != 6 {
		t.Errorf("got %+v, want the way before the change", line)
	}
	for want, arguments := range map[string][]string{
		"every 20 seconds": {"show", "Server"},
		"every 5 seconds":  {"show", "Server", "--hop", "1"},
	} {
		r := runInWindow(t, home, minutesAfter(changed.noon, 0, 61), arguments...)
		requireSuccess(t, r)
		requireContains(t, withoutLineBreaks(r.stdout), want)
	}
}

// The usual round-trip time is calculated from the hours before the window. Hours with another host must not
// be included.
func TestTheUsualTimeBeginsAtTheChangeOfTheHost(t *testing.T) {
	noon := noonOfYesterday(t)
	near := testComputer{
		start:   noon.Add(-8 * time.Hour),
		end:     noon,
		targets: []testTarget{{identifier: "Internet.Server", host: "192.0.2.10", ping: answersAfter(4)}},
	}
	far := testComputer{
		start:   noon,
		end:     noon.Add(8 * time.Hour),
		targets: []testTarget{{identifier: "Internet.Server", host: "192.0.2.99", ping: answersAfter(90)}},
	}
	home := near.install(t)
	far.record(t, dataDirectoryIn(home))
	writeConfig(t, home, far.configuration())
	usualTimeAt := func(minute float64) *float64 {
		t.Helper()
		r := runInWindow(t, home, minutesAfter(noon, minute, minute+5), "diagnose", "--json")
		requireSuccess(t, r)
		var document analysis.DiagnoseDocument
		decodeDocument(t, r, &document)
		if document.Location != diagnosis.LocationOK {
			t.Errorf("the location %v minutes after the change is %s, want ok", minute, document.Location)
		}
		return document.Targets[0].UsualMedianMilliseconds
	}
	if usual := usualTimeAt(30); usual != nil {
		t.Errorf("the usual time is %v ms soon after the change, want none", *usual)
	}
	if usual := usualTimeAt(420); usual == nil || *usual != 90 {
		t.Errorf("the usual time is %v ms seven hours after the change, want 90", usual)
	}
	if usual := usualTimeAt(-30); usual == nil || *usual != 4 {
		t.Errorf("the usual time is %v ms before the change, want 4", usual)
	}
}

func TestLoadBeginsAtTheChangeOfTheHost(t *testing.T) {
	changed := installChangedHost(t)
	window := minutesAfter(changed.noon, 0, 120)
	r := runInWindow(t, changed.home, window, "load", "--json")
	requireSuccess(t, r)
	var document loadDocument
	decodeDocument(t, r, &document)
	if idle := document.Targets[0].Idle; idle.Minutes != 59 || *idle.LossPercent != 0 || *idle.MedianMilliseconds != 14 {
		t.Errorf("got the idle minutes %+v, want those of the right host", idle)
	}
	r = runInWindow(t, changed.home, minutesAfter(changed.noon, 0, 61), "load", "--json")
	requireSuccess(t, r)
	decodeDocument(t, r, &document)
	if host := document.Targets[0].Host; host != "192.0.2.99" {
		t.Errorf("the minutes before the change belong to %s, want the wrong host", host)
	}
	r = runInWindow(t, changed.home, window, "load")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "The host, the probe or a setting changed for Internet.Server at ")
}
