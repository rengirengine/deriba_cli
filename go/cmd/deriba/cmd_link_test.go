package main

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/probe"
)

// replaceLinkReading makes `deriba link` use this report instead of a measurement until the test ends.
func replaceLinkReading(t *testing.T, report probe.LinkReport) {
	t.Helper()
	previousReadLink := readLink
	previousDuration := linkSampleDuration
	readLink = func(context.Context, time.Duration, string) probe.LinkReport { return report }
	linkSampleDuration = time.Second
	t.Cleanup(func() {
		readLink = previousReadLink
		linkSampleDuration = previousDuration
	})
}

// wifiLinkReport returns the report of a computer that is connected over Wi-Fi and uses a VPN.
func wifiLinkReport() probe.LinkReport {
	report := probe.LinkReport{
		Sample: link.Sample{
			InterfaceName:        "en0",
			TunnelInterfaceNames: []string{"utun4"},
			Throughput:           link.Throughput{ReceivedBitsPerSecond: 1_250_000, SentBitsPerSecond: 310_000},
			WiFi: &link.WiFi{
				NetworkName:                   "Home",
				AccessPoint:                   "aa:bb:cc:dd:ee:ff",
				Channel:                       36,
				BandGigahertz:                 5,
				ChannelWidthMegahertz:         80,
				SignalDBm:                     -52,
				NoiseDBm:                      -94,
				TransmitRateMegabitsPerSecond: 866,
				PHYMode:                       "802.11ac",
			},
		},
	}
	return report
}

func TestLinkPrintsItsReading(t *testing.T) {
	home := t.TempDir()
	replaceLinkReading(t, wifiLinkReport())
	r := runCLI(t, home, "link")
	requireSuccess(t, r)
	requireContains(t, r.stdout,
		"This computer is connected to the router over Wi-Fi (en0).",
		"network    Home (access point aa:bb:cc:dd:ee:ff)",
		"channel    36 in the 5 GHz band, 80 MHz wide (802.11ac)",
		"signal     -52 dBm (strong), noise -94 dBm, signal-to-noise ratio 42 dB",
		"link rate  866 Mbit/s",
		"traffic    1.25 Mbit/s received and 310 kbit/s sent, measured over 1 second",
		"\n  tunnel     The computer sends its internet traffic through the point-to-point interface utun4,\n"+
			"             which usually belongs to a VPN.\n")

	r = runCLI(t, home, "link", "--json")
	requireSuccess(t, r)
	var document linkDocument
	decodeDocument(t, r, &document)
	if jsonvalue.ZeroWhenNull(document.InterfaceName) != "en0" || !slices.Equal(document.TunnelInterfaceNames, []string{"utun4"}) || *document.ReceivedBitsPerSecond != 1_250_000 {
		t.Errorf("the reading is %+v", document)
	}
	if document.WiFi.Channel == nil || *document.WiFi.SignalDBm != -52 || *document.SignalStrength != link.SignalStrong {
		t.Errorf("the reading of the Wi-Fi is %+v with the signal strength %v", document.WiFi, document.SignalStrength)
	}
	requireContains(t, r.stdout, `"problems": []`)
}

func TestLinkOverACable(t *testing.T) {
	home := t.TempDir()
	report := wifiLinkReport()
	report.Sample.WiFi = nil
	report.Sample.TunnelInterfaceNames = nil
	report.WiFiError = errors.New("the Wi-Fi program is missing")
	replaceLinkReading(t, report)
	r := runCLI(t, home, "link")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "This computer is connected to the router through en0.\n",
		"note: Deriba cannot read the Wi-Fi connection of en0: the Wi-Fi program is missing")
	if strings.Contains(r.stdout, "tunnel") || strings.Contains(r.stdout, "signal") {
		t.Errorf("a wired link without a tunnel has Wi-Fi or tunnel rows:\n%s", r.stdout)
	}
	r = runCLI(t, home, "link", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"wifi": null`, `"signal_strength": null`, `"tunnel_interface_names": []`)
}

func TestLinkWithoutARoute(t *testing.T) {
	home := t.TempDir()
	replaceLinkReading(t, probe.LinkReport{Sample: link.Sample{Throughput: link.UnknownThroughput()}})
	r := runCLI(t, home, "link")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "Deriba cannot examine the link to the router, because this computer is not connected to the internet.")
	r = runCLI(t, home, "link", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"interface_name": null`, `"received_bits_per_second": null`, "this computer is not connected to the internet")
}

func TestLinkReportsUnreadableCounters(t *testing.T) {
	home := t.TempDir()
	report := wifiLinkReport()
	report.Sample.Throughput = link.UnknownThroughput()
	report.CountersError = errors.New("reading the counters of en0: permission denied")
	replaceLinkReading(t, report)
	r := runCLI(t, home, "link")
	requireSuccess(t, r)
	requireContains(t, r.stdout, "note: Deriba cannot measure the traffic of en0: reading the counters of en0")
	if strings.Contains(r.stdout, "  traffic  ") {
		t.Errorf("the reading has a traffic row without counters:\n%s", r.stdout)
	}
}

// loopbackInterfaceName returns the name of an interface that exists on every computer.
func loopbackInterfaceName() string {
	if runtime.GOOS == "linux" {
		return "lo"
	}
	return "lo0"
}

func TestLinkFollowPrintsALinePerInterval(t *testing.T) {
	loopback := loopbackInterfaceName()
	report := wifiLinkReport()
	report.Sample.InterfaceName = loopback
	replaceLinkReading(t, report)
	previousInterval := linkFollowInterval
	linkFollowInterval = 10 * time.Millisecond
	t.Cleanup(func() { linkFollowInterval = previousInterval })

	for _, outputJSON := range []bool{false, true} {
		output := &synchronizedBuffer{}
		invocation := &invocation{stdout: output, stderr: output}
		stop := make(chan struct{})
		finished := make(chan int)
		go func() {
			finished <- followLink(invocation, linkOptions{follow: true, outputJSON: outputJSON}, stop)
		}()
		want := "  " + loopback + "  received "
		if outputJSON {
			want = `{"interface_name":"` + loopback + `","occurred_at_unix_seconds":`
		}
		// Wait for more than linkFollowRefreshTicks lines, so that the test includes a refresh.
		deadline := time.Now().Add(5 * time.Second)
		for strings.Count(output.String(), want) < 7 {
			if time.Now().After(deadline) {
				t.Fatalf("the output lacks 7 lines with %q:\n%s", want, output.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
		close(stop)
		if exitCode := <-finished; exitCode != exitSuccess {
			t.Fatalf("exit code %d:\n%s", exitCode, output.String())
		}
		if outputJSON {
			firstLine, _, _ := strings.Cut(output.String(), "\n")
			requireDocumentedForm(t, firstLine, "json.md", "`deriba link`", 1)
			requireContains(t, firstLine, `"signal_dbm":-52,"signal_strength":"strong"}`)
			continue
		}
		requireContains(t, output.String(), "Press Ctrl-C to end the measurement.", "signal -52 dBm (strong)\n")
	}
}

func TestLinkFollowRefusesTheOptionsOfTheHistory(t *testing.T) {
	for option, value := range map[string]string{"--last": "3h", "--since": "today", "--until": "now", "--config": "file"} {
		_, problem := parseLinkOptions(newTestInvocation(t.TempDir()), []string{"--follow", option, value})
		if problem == nil || !strings.Contains(problem.firstLine, option+" does not have an effect with --follow. Remove "+option+" or --follow") {
			t.Errorf("%s: got the problem %v", option, problem)
		}
	}
}

func TestLinkFollowFailsWithoutCounters(t *testing.T) {
	report := wifiLinkReport()
	report.Sample.InterfaceName = "deriba-test-missing0"
	replaceLinkReading(t, report)
	output := &synchronizedBuffer{}
	invocation := &invocation{stdout: output, stderr: output}
	exitCode := followLink(invocation, linkOptions{follow: true}, make(chan struct{}))
	if exitCode != exitFailure || !strings.Contains(output.String(), "deriba: cannot read the traffic of deriba-test-missing0: ") {
		t.Fatalf("exit code %d:\n%s", exitCode, output.String())
	}
}
