package main

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"deriba/internal/link"
)

// loadComputer returns a computer that measured two targets for two hours. It sent data for 10 minutes and
// received data for 13 minutes. The traffic of one minute is unknown. The upload affected only the target
// Cloudflare.
func loadComputer() testComputer {
	end := time.Now().Truncate(time.Minute)
	start := end.Add(-2 * time.Hour)
	upload := minutesAfter(start, 20, 30)
	download := minutesAfter(start, 50, 63)
	readLink := func(minuteStartedAt time.Time) link.Sample {
		sample := link.Sample{InterfaceName: "en0", Throughput: link.Throughput{ReceivedBitsPerSecond: 100_000, SentBitsPerSecond: 50_000}}
		switch {
		case upload.contains(minuteStartedAt):
			sample.Throughput = link.Throughput{ReceivedBitsPerSecond: 300_000, SentBitsPerSecond: 8e6}
		case download.contains(minuteStartedAt):
			sample.Throughput = link.Throughput{ReceivedBitsPerSecond: 40e6, SentBitsPerSecond: 1.5e6}
		case minuteStartedAt.Equal(start.Add(100 * time.Minute)):
			return link.Sample{Throughput: link.UnknownThroughput()}
		}
		return sample
	}
	return testComputer{
		start: start,
		end:   end,
		targets: []testTarget{
			{
				identifier: "Internet.Cloudflare",
				host:       "1.1.1.1",
				interval:   10 * time.Second,
				ping:       answersAfter(10).slowerIn(upload, 90).losingIn(upload, 5),
			},
			{identifier: "Internet.Quad9", host: "9.9.9.9", interval: 10 * time.Second, ping: answersAfter(25)},
		},
		readLink: readLink,
	}
}

// runLoadSince runs `deriba load` for the entire measurement and returns the output without its line breaks.
func runLoadSince(t *testing.T, home string, computer testComputer, arguments ...string) string {
	t.Helper()
	since := strconv.FormatInt(computer.start.Unix(), 10)
	r := runCLI(t, home, append([]string{"load", "--since", since}, arguments...)...)
	requireSuccess(t, r)
	return withoutLineBreaks(r.stdout)
}

func TestLoadComparesTheMinutesWithTheTrafficOfTheLink(t *testing.T) {
	computer := loadComputer()
	home := computer.install(t)
	words := runLoadSince(t, home, computer)
	requireContains(t, words,
		"In the idle minutes, the computer received and sent less than 1.00 Mbit/s.",
		"target traffic minutes median ms loss %",
		"Internet.Cloudflare idle 96 10.0 0.0 receiving 13 10.0 0.0 sending 10 90.0 20.0",
		"Internet.Quad9 idle 96 25.0 0.0 receiving 13 25.0 0.0 sending 10 25.0 0.0",
		"Internet.Cloudflare responded more slowly and lost more pings while the computer sent data. "+
			"Compared with the idle minutes, the median round-trip time increased from 10.0 ms to 90.0 ms and the packet loss from 0.0% to 20.0%.",
		"Deriba omits 1 minute for which the recorder did not store the traffic of the computer.")
	if strings.Contains(words, "Internet.Quad9 responded") || strings.Contains(words, "received data") {
		t.Errorf("the findings name a target or a direction without an effect:\n%s", words)
	}

	// Only the download exceeds this rate.
	words = runLoadSince(t, home, computer, "quad9", "--busy-above", "10M")
	requireContains(t, words, "received and sent less than 10.0 Mbit/s", "Internet.Quad9 idle 106", "receiving 13 25.0 0.0", "sending 0 - -",
		"The traffic of this computer did not noticeably increase the round-trip times or the packet loss of this target.")
	if strings.Contains(words, "Cloudflare") {
		t.Errorf("the table of one target names another target:\n%s", words)
	}
}

func TestTheDocumentOfLoad(t *testing.T) {
	computer := loadComputer()
	home := computer.install(t)
	r := runCLI(t, home, "load", "--since", strconv.FormatInt(computer.start.Unix(), 10), "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba load`", 0)
	var document loadDocument
	decodeDocument(t, r, &document)
	if document.BusyAboveBitsPerSecond != 1e6 || len(document.Findings) != 1 || len(document.Targets) != 2 || document.WindowStartUnixSeconds != computer.start.Unix() {
		t.Fatalf("the document is %+v", document)
	}
	cloudflare := document.Targets[0]
	if cloudflare.TargetIdentifier != "Internet.Cloudflare" || cloudflare.SendingEffect != "slower_and_more_loss" ||
		cloudflare.ReceivingEffect != "none" || cloudflare.MinutesWithoutLink != 1 || *cloudflare.Sending.LossPercent != 20 ||
		*cloudflare.Sending.MedianMilliseconds != 90 || *cloudflare.Idle.MedianMilliseconds != 10 {
		t.Errorf("the line of Cloudflare is %+v", cloudflare)
	}
	quad9 := document.Targets[1]
	if quad9.SendingEffect != "none" || quad9.ReceivingEffect != "none" || quad9.Problem != "" {
		t.Errorf("the line of Quad9 is %+v", quad9)
	}
}

func TestLoadSaysWhyItCannotCompare(t *testing.T) {
	quiet := loadComputer()
	quiet.readLink = func(time.Time) link.Sample {
		return link.Sample{InterfaceName: "en0"}
	}
	busy := loadComputer()
	busy.readLink = func(time.Time) link.Sample {
		return link.Sample{InterfaceName: "en0", Throughput: link.Throughput{ReceivedBitsPerSecond: 9e6}}
	}
	withoutLink := loadComputer()
	withoutLink.readLink = nil
	cases := []struct {
		name     string
		computer testComputer
		want     string
	}{
		{"an idle link", quiet, "because the time window contains fewer than 3 receiving and fewer than 3 sending minutes. Select a longer time window,"},
		{"a link that is always busy", busy, "because the time window contains fewer than 3 idle minutes. " +
			"Select a higher rate with --busy-above, which increases the number of idle minutes."},
		{"a link that the recorder did not read", withoutLink, "Deriba cannot compare the minutes, " +
			"because the recorder did not store the traffic of the computer during this time window."},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			words := runLoadSince(t, testCase.computer.install(t), testCase.computer)
			requireContains(t, words, testCase.want)
			if strings.Contains(words, "did not noticeably increase") || strings.Contains(words, "Compared with the idle minutes") {
				t.Errorf("the output contains a wrong sentence:\n%s", words)
			}
		})
	}
}

func TestLoadOfTargetsWithoutMeasurements(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, loadComputer().configuration())
	r := runCLI(t, home, "load")
	requireSuccess(t, r)
	requireContains(t, wordsOf(r.stdout), "). Results for Internet.Cloudflare and Internet.Quad9 are not available yet. "+
		"Run `deriba start` to start the recorder, which measures your connection in the background.")
	r = runCLI(t, home, "load", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"findings": []`, `"receiving_effect": "unknown"`, `"median_milliseconds": null`,
		`"problem": "Internet.Cloudflare has not been measured yet"`)
}

func TestLoadWithADamagedFileOfTheLink(t *testing.T) {
	computer := loadComputer()
	home := computer.install(t)
	path := filepath.Join(dataDirectoryIn(home), "history", "link.history")
	damageHistory(t, path)
	r := runCLI(t, home, "load")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, "deriba: Deriba cannot use the file "+path+" with stored measurements, because ") {
		t.Errorf("exit code %d, stderr:\n%s", r.exitCode, r.stderr)
	}
}

func TestLoadReadsTheMinutesThatAreKept(t *testing.T) {
	computer := loadComputer()
	home := computer.install(t)
	r := runCLI(t, home, "load", "--last", "1y", "--json")
	requireSuccess(t, r)
	var document loadDocument
	decodeDocument(t, r, &document)
	keptSeconds := document.WindowEndUnixSeconds - document.WindowStartUnixSeconds
	if math.Abs(float64(keptSeconds-90*86400)) > 1 || document.Targets[0].Idle.Minutes != 96 {
		t.Errorf("the window has %d seconds with %d idle minutes, want 90 days with 96", keptSeconds, document.Targets[0].Idle.Minutes)
	}
	r = runCLI(t, home, "load", "--last", "1d", "--until", "100d")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, "load compares the statistics per minute, which the recorder deletes after 90 days. Select a later time window") {
		t.Errorf("exit code %d for a window before the kept minutes, stderr:\n%s", r.exitCode, r.stderr)
	}
}

func TestLoadChecksItsArguments(t *testing.T) {
	replaceNetworkQuality(t, fakeNetworkQualityOutput, nil)
	home := t.TempDir()
	writeConfig(t, home, loadComputer().configuration())
	cases := []struct {
		arguments []string
		want      string
	}{
		{[]string{"load", "--busy-above", "fast"}, `"fast" is not a valid value for --busy-above. Use a rate in bits per second above 0, such as 500k, 2M or 1G`},
		{[]string{"load", "--busy-above", "0"}, `"0" is not a valid value for --busy-above`},
		{[]string{"load", "Cloudflare", "Quad9"}, `load accepts at most one TARGET. Remove "Quad9"`},
		{[]string{"load", "--measure", "Cloudflare"}, `load --measure tests the connection of this computer and does not accept a TARGET. Remove "Cloudflare"`},
		{[]string{"load", "--measure", "--last", "24h"}, "--last does not have an effect with --measure. Remove --last or --measure"},
		{[]string{"load", "--measure", "--since", "today"}, "--since does not have an effect with --measure"},
		{[]string{"load", "--measure", "--until", "now"}, "--until does not have an effect with --measure"},
		{[]string{"load", "--measure", "--busy-above", "1M"}, "--busy-above does not have an effect with --measure"},
		{[]string{"load", "--measure", "--config", "file"}, "--config does not have an effect with --measure"},
	}
	for _, testCase := range cases {
		r := runCLI(t, home, testCase.arguments...)
		if r.exitCode != exitUsage || !strings.Contains(r.stderr, testCase.want) {
			t.Errorf("deriba %q: exit code %d, stderr:\n%s", testCase.arguments, r.exitCode, r.stderr)
		}
	}
	r := runCLI(t, home, "load", "Nowhere")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, "Nowhere") {
		t.Errorf("an unknown target: %+v", r)
	}
	r = runCLI(t, home, "load", "Internet")
	if r.exitCode != exitFailure || !strings.Contains(r.stderr, "Internet is a group of targets and does not have measurements of its own") {
		t.Errorf("a group: %+v", r)
	}
}

func TestParseBitRate(t *testing.T) {
	for text, want := range map[string]float64{"500k": 500_000, "2M": 2_000_000, "1.5m": 1_500_000, "1G": 1e9, "750": 750, "1K": 1000} {
		got, isRate := parseBitRate(text)
		if !isRate || got != want {
			t.Errorf("parseBitRate(%q) = %v, %v, want %v", text, got, isRate, want)
		}
	}
	for _, text := range []string{"", "fast", "-1M", "1 M", "1Mbit", "0", "0k", "1e6", "M"} {
		if got, isRate := parseBitRate(text); isRate {
			t.Errorf("parseBitRate(%q) = %v, want no rate", text, got)
		}
	}
}
