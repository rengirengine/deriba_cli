package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"deriba/internal/link"
)

// linkHour returns a computer that read its link for one hour. In each minute, it received as many Mbit/s as
// the number of the minute, starting at 1. The signal is weak in the second half of the hour, and the
// computer uses a VPN in the last quarter. Every fourth reading failed.
func linkHour() testComputer {
	end := time.Now().Truncate(time.Minute)
	start := end.Add(-time.Hour)
	readLink := func(minuteStartedAt time.Time) link.Sample {
		number := int(minuteStartedAt.Sub(start)/time.Minute) + 1
		if number%4 == 0 {
			return link.Sample{Throughput: link.UnknownThroughput()}
		}
		sample := link.Sample{
			InterfaceName: "en0",
			Throughput:    link.Throughput{ReceivedBitsPerSecond: float64(number) * 1e6, SentBitsPerSecond: 250_000},
			WiFi:          &link.WiFi{SignalDBm: -51, NoiseDBm: -94, TransmitRateMegabitsPerSecond: 866},
		}
		if number > 30 {
			sample.WiFi.SignalDBm = -75
		}
		if number > 45 {
			sample.TunnelInterfaceNames = []string{"utun4"}
		}
		return sample
	}
	return testComputer{
		start:    start,
		end:      end,
		targets:  []testTarget{{identifier: "Internet.Cloudflare", host: "1.1.1.1", interval: 10 * time.Second, ping: answersAfter(10)}},
		readLink: readLink,
	}
}

func TestLinkSummarizesTheStoredSamples(t *testing.T) {
	replaceLinkReading(t, wifiLinkReport())
	computer := linkHour()
	home := computer.install(t)
	since := strconv.FormatInt(computer.start.Unix(), 10)

	r := runCLI(t, home, "link", "--since", since)
	requireSuccess(t, r)
	_, table, _ := strings.Cut(r.stdout, ", calculated from averages of 1 minute:\n")
	requireRow(t, table, "latest", "average", "lowest", "highest")
	requireRow(t, table, "received", "59.0 Mbit/s", "30.0 Mbit/s", "1.00 Mbit/s", "59.0 Mbit/s")
	requireRow(t, table, "sent", "250 kbit/s", "250 kbit/s", "250 kbit/s", "250 kbit/s")
	requireRow(t, table, "signal", "-75 dBm", "-63 dBm", "-75 dBm", "-51 dBm")
	requireRow(t, table, "noise", "-94 dBm", "-94 dBm", "-94 dBm", "-94 dBm")
	requireRow(t, table, "link rate", "866 Mbit/s", "866 Mbit/s", "866 Mbit/s", "866 Mbit/s")
	requireRow(t, table, "VPN or tunnel in use", "100%", "24%", "0%", "100%")
	requireContains(t, table, "\nDeriba omits 15 minutes of this time window, for which the recorder has not stored any values.\n")

	r = runCLI(t, home, "link", "--since", since, "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba link`", 0)
	var document linkDocument
	decodeDocument(t, r, &document)
	stored := document.History
	if stored.StartUnixSeconds != computer.start.Unix() || stored.EndUnixSeconds != computer.end.Unix() ||
		stored.ResolutionSeconds != 60 || len(stored.Rows) != 60 {
		t.Fatalf("the history has %d rows of %d seconds from %d to %d, want an hour of minutes from %d",
			len(stored.Rows), stored.ResolutionSeconds, stored.StartUnixSeconds, stored.EndUnixSeconds, computer.start.Unix())
	}
	strong, weak, unknown := stored.Rows[0], stored.Rows[58], stored.Rows[59]
	if *strong.SignalStrength != link.SignalStrong || *strong.SignalDBm != -51 || strong.EndUnixSeconds != computer.start.Unix()+60 {
		t.Errorf("the first row is %+v, want a strong signal", strong)
	}
	if *weak.SignalStrength != link.SignalWeak || *weak.ReceivedBitsPerSecond != 59e6 || *weak.TunnelShare != 1 {
		t.Errorf("the row before the last one is %+v, want a weak signal and a VPN", weak)
	}
	if unknown.SignalStrength != nil || unknown.ReceivedBitsPerSecond != nil || unknown.TunnelShare != nil {
		t.Errorf("the last row is %+v, want unknown values", unknown)
	}
}

// Each row of this window covers two minutes. In the second half of the window, only one of the two minutes
// has a reading.
func TestLinkCountsARowByItsKnownMinutes(t *testing.T) {
	replaceLinkReading(t, wifiLinkReport())
	end := time.Now().Truncate(time.Hour)
	computer := testComputer{
		start:   end.Add(-18 * time.Hour),
		end:     end,
		targets: []testTarget{{identifier: "Internet.Cloudflare", host: "1.1.1.1", interval: time.Minute, ping: answersAfter(10)}},
		readLink: func(minuteStartedAt time.Time) link.Sample {
			receivedBitsPerSecond := 10e6
			if !minuteStartedAt.Before(end.Add(-9 * time.Hour)) {
				receivedBitsPerSecond = 1e6
				if minuteStartedAt.Minute()%2 == 1 {
					return link.Sample{Throughput: link.UnknownThroughput()}
				}
			}
			return link.Sample{InterfaceName: "en5", Throughput: link.Throughput{ReceivedBitsPerSecond: receivedBitsPerSecond}}
		},
	}
	home := computer.install(t)
	window := testPeriod{start: computer.start, end: end}

	r := runInWindow(t, home, window, "link")
	requireSuccess(t, r)
	_, table, _ := strings.Cut(r.stdout, ", calculated from averages of 2 minutes:\n")
	requireRow(t, table, "received", "1.00 Mbit/s", "7.00 Mbit/s", "1.00 Mbit/s", "10.0 Mbit/s")
	requireContains(t, table, "\nDeriba omits 4.5 hours of this time window, for which the recorder has not stored any values.\n")

	r = runInWindow(t, home, window, "link", "--json")
	requireSuccess(t, r)
	var document linkDocument
	decodeDocument(t, r, &document)
	rows := document.History.Rows
	if first, last := rows[0], rows[len(rows)-1]; first.KnownMinutes != 2 || last.KnownMinutes != 1 {
		t.Errorf("the first row has %d known minutes and the last one %d, want 2 and 1", first.KnownMinutes, last.KnownMinutes)
	}
}

func TestLinkWithoutStoredSamples(t *testing.T) {
	replaceLinkReading(t, wifiLinkReport())
	problem := "the recorder, which stores one sample of the link per minute, has not stored any samples yet. Run `deriba status` to check whether it is running"
	computer := linkHour()
	computer.readLink = nil
	home := computer.install(t)
	r := runCLI(t, home, "link")
	requireSuccess(t, r)
	const prefix = "Deriba cannot summarize the earlier values of the link: "
	requireContains(t, wordsOf(r.stdout), "This computer is connected to the router over Wi-Fi (en0).", prefix+problem+".")
	r = runCLI(t, home, "link", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"history": null`, `"history_problem": "`+problem+`"`)

	withoutConfiguration := t.TempDir()
	r = runCLI(t, withoutConfiguration, "link")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "This computer is connected to the router over Wi-Fi (en0).",
		prefix+"the recorder has not stored any samples of the link, because the configuration file does not exist. Run `deriba config init` to create it.")
}

func TestLinkWithAWindowThatIsShorterThanAMinute(t *testing.T) {
	replaceLinkReading(t, wifiLinkReport())
	home := linkHour().install(t)
	r := runCLI(t, home, "link", "--last", "30s")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "Deriba cannot summarize the earlier values of the link: this time window does not contain a complete period of 1 minute yet, because",
		"Use a longer time window, such as `--last 10m`.")
	r = runCLI(t, home, "link", "--last", "30s", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"history": null`)
	// The option --last does not help with an earlier window, so the message suggests a length instead.
	hourAgo := time.Now().Truncate(time.Minute).Add(-time.Hour)
	r = runInWindow(t, home, testPeriod{start: hourAgo, end: hourAgo.Add(30 * time.Second)}, "link")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "this time window is too short, because the stored results cover periods of 1 minute. Select a time window of at least 2 minutes.")
}

func TestLinkWithADamagedFile(t *testing.T) {
	replaceLinkReading(t, wifiLinkReport())
	computer := linkHour()
	home := computer.install(t)
	path := filepath.Join(dataDirectoryIn(home), "history", "link.history")
	damageHistory(t, path)
	r := runCLI(t, home, "link")
	if r.exitCode != exitFailure {
		t.Fatalf("exit code %d, want a failure:\n%s", r.exitCode, r.stdout)
	}
	requireContains(t, r.stderr, "deriba: Deriba cannot use the file "+path+" with stored measurements, because ")
}
