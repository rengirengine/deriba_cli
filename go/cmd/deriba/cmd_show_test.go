package main

import (
	"strings"
	"testing"
	"time"
)

func requireLine(t *testing.T, text string, line string) {
	t.Helper()
	if !strings.Contains("\n"+text, "\n"+line+"\n") {
		t.Fatalf("output lacks the line %q:\n%s", line, text)
	}
}

func TestShowDrawsTheMeasurementsOfATarget(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, 0, 180), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	// Each column represents three minutes. The line has one gap while the computer slept and one while all
	// pings were lost.
	requireLine(t, r.stdout, "Internet.Cloudflare")
	requireLine(t, r.stdout, "     ━━━━━━━━━━     ━━━━━━━━━━━━━━━━━━━━━━━━━  ━━━━━━━━━━━━━━━━━━ 12.0 ms")
	requireLine(t, r.stdout, "             12:30     13:00     13:30     14:00     14:30")
	requireLine(t, r.stdout, "lost                     55                  ××")
	requireContains(t, withoutLineBreaks(r.stdout),
		"Round-trip times to 192.0.2.1 in ms,",
		"The line represents the median round-trip time in periods of 3 minutes, which averaged 12.0 ms and was 12.0 ms at the end.",
		"The packet loss averaged 4.5% and was 0.0% at the end, with a maximum of 100.0% at 14:00.",
		"Deriba measures this target every 5 seconds with the probe ICMP.")
}

func TestShowDividesAShortWindowIntoMinutes(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, 119, 129), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	// Each of the ten minutes is six columns wide.
	requireLine(t, r.stdout, "     ━━━━━━                                    ━━━━━━━━━━━━━━━━━━ 12.0 ms")
	requireLine(t, r.stdout, "lost       "+strings.Repeat("×", 36))
}

func TestShowOfATimeWithoutAnswers(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, 120, 126), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	requireLine(t, r.stdout, "lost "+strings.Repeat("×", 60))
	requireContains(t, withoutLineBreaks(r.stdout), "All pings during this time window were lost.")

	// Pings that could not be sent also count as lost.
	r = runInWindow(t, home, minutesAfter(noon, 90, 96), "show", "Quad9", "--width", "60")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "All pings during this time window were lost.")
}

// The history contains minutes for 90 days and hours for five years.
func TestShowDrawsHoursWhenTheMinutesAreNotKeptAnymore(t *testing.T) {
	longAgo := noonOfYesterday(t).AddDate(0, 0, -100)
	home := computerWithLosses(longAgo).install(t)
	r := runInWindow(t, home, minutesAfter(longAgo, 0, 360), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	// Each of the six hours is ten columns wide. The computer measured only during the first three.
	requireLine(t, r.stdout, "     ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━                               12.0 ms")
	requireLine(t, r.stdout, "lost           11111111112222222222")
}

func TestShowNamesTheStartOfTheMeasurement(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, -60, 60), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout), "The first stored measurement took place at 12:00.")

	r = runInWindow(t, home, minutesAfter(noon, -180, -60), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	requireContains(t, withoutLineBreaks(r.stdout),
		"Although Deriba measures this target every 5 seconds with the probe ICMP, this time window does not contain any measurements. "+
			"The first stored measurement took place at 12:00 on "+noon.Format("Jan 2")+", after the end of this time window.")
}

// In a long window, the chart of a new target contains only gaps until the first row with measurements is
// complete.
func TestShowSaysWhenTheFirstPartWithMeasurementsEnds(t *testing.T) {
	noon := noonOfYesterday(t)
	home := computerWithLosses(noon).install(t)
	r := runInWindow(t, home, minutesAfter(noon, -720, 10), "show", "Cloudflare", "--width", "60")
	requireSuccess(t, r)
	date := noon.Format(time.DateOnly)
	want := "The recorder began to measure Internet.Cloudflare at " + date + " 12:00. " +
		"Deriba can draw a chart of this time window from " + date + " 12:15 on, because it summarizes the measurements in periods of 15 minutes. " +
		"Use a shorter time window, such as `--last 10m`, to see the measurements sooner."
	if text := withoutLineBreaks(r.stdout); text != want {
		t.Errorf("got %q, want %q", text, want)
	}
}

func TestShowDrawsTheChartOfAHop(t *testing.T) {
	noon := noonOfYesterday(t)
	hour := minutesAfter(noon, 0, 60)
	home := computerWithRoute(noon, answersAfter(14),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.1", ping: answersAfter(8).losingIn(hour, 2)},
	).install(t)
	r := runInWindow(t, home, hour, "show", "Cloudflare", "--hop", "2", "--width", "60")
	requireSuccess(t, r)
	requireLine(t, r.stdout, "Internet.Cloudflare, router at hop 2")
	requireContains(t, withoutLineBreaks(r.stdout),
		"Round-trip times to 198.51.100.1 in ms,",
		"which averaged 8.00 ms and was 8.00 ms at the end.",
		"The packet loss averaged 50.0% and was 50.0% at the end, with a maximum of 50.0% ",
		"Deriba measures this router every 5 seconds with the probe Traceroute.")
}

func TestShowRequiresOneTarget(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Quad9\nhost = 192.0.2.9\n")
	r := runCLI(t, home, "show")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "Internet.Quad9") {
		t.Errorf("show without a target must name the targets: %+v", r)
	}
}
