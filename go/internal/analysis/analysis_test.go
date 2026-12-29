package analysis

import (
	"go/parser"
	"go/token"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"deriba/internal/diagnosis"
	"deriba/internal/outage"
	"deriba/internal/pinglog"
	"deriba/internal/record"
	"deriba/internal/sampler"
	"deriba/internal/timeline"
)

// now is the current time in the tests. The windows end at this time.
var now = time.Date(2026, 12, 20, 18, 30, 0, 0, time.FixedZone("UTC+3", 3*3600))

func windowOfMinutes(count int) Window {
	return Window{Start: now.Add(-time.Duration(count) * time.Minute), End: now}
}

func secondsAgo(seconds float64) float64 {
	return float64(now.Unix()) - seconds
}

// newTarget returns a target that is pinged every second. It has one minute for each packet loss in percent,
// and the last minute ends now.
func newTarget(identifier string, address string, medianMilliseconds float64, lossPercents ...float64) Target {
	target := Target{TargetIdentifier: identifier, Host: "_gateway", IntervalSeconds: 1}
	if strings.HasPrefix(identifier, "Internet.") {
		target.Host = strings.ToLower(identifier) + ".example.com"
	}
	for index, lossPercent := range lossPercents {
		row := Row{Address: address, Row: outage.Row{
			Period: outage.Period{
				StartUnixSeconds: secondsAgo(float64(60 * (len(lossPercents) - index))),
				EndUnixSeconds:   secondsAgo(float64(60 * (len(lossPercents) - index - 1))),
			},
			Pings:              60,
			LostPings:          60 * lossPercent / 100,
			MeasuredSeconds:    60,
			LossPercent:        lossPercent,
			MedianMilliseconds: medianMilliseconds,
		}}
		if lossPercent > 0 {
			row.Reason = sampler.ReasonNoAnswer
		}
		if lossPercent == 100 {
			row.MedianMilliseconds = math.NaN()
		}
		target.Rows = append(target.Rows, row)
	}
	return target
}

func network(interfaceName string, isWiFi bool, gatewayAddress string) pinglog.NetworkDocument {
	return pinglog.NetworkDocument{
		IsConnected:      true,
		InterfaceName:    &interfaceName,
		IsWiFi:           &isWiFi,
		GatewayAddresses: []string{gatewayAddress},
	}
}

func networkSince(unixSeconds float64, network pinglog.NetworkDocument) *pinglog.NetworkRecord {
	return &pinglog.NetworkRecord{UnixSeconds: unixSeconds, Network: network}
}

// newSilenceRecord returns a silence that lasts for the given number of seconds, or an ongoing silence if
// this number is 0.
func newSilenceRecord(targetIdentifier string, address string, startUnixSeconds float64, seconds float64, network pinglog.NetworkDocument) *pinglog.SilenceRecord {
	reason := string(sampler.ReasonNoAnswer)
	silence := &pinglog.SilenceRecord{
		TargetIdentifier:   targetIdentifier,
		Address:            &address,
		StartedUnixSeconds: startUnixSeconds,
		Reason:             &reason,
		Network:            network,
	}
	if seconds > 0 {
		end := startUnixSeconds + seconds
		silence.EndedUnixSeconds = &end
	}
	return silence
}

func TestDiagnoseReadsTheMeasurementsOfTheTargets(t *testing.T) {
	home := network("en0", true, "192.168.1.1")
	router := newTarget("Local.Router", "192.168.1.1", 3, 0, 0, 0)
	router.Statistics = record.Statistics{Sent: 180, MeasuredSeconds: 180, MedianMilliseconds: 3}
	silent := newTarget("Internet.A", "192.0.2.1", 12, 0, 0)
	silent.Rows = silent.Rows[:1]
	silent.MeasuresHops = true
	silent.Statistics = record.Statistics{
		Sent:               120,
		Lost:               60,
		MeasuredSeconds:    120,
		LossPercent:        50,
		Reason:             sampler.ReasonNoAnswer,
		MedianMilliseconds: 12,
	}
	lossy := newTarget("Internet.B", "192.0.2.2", 20, 20, 20, 20)
	lossy.IPVersion = 4
	lossy.Statistics = record.Statistics{
		Sent:               180,
		Lost:               36,
		MeasuredSeconds:    180,
		LossPercent:        20,
		Reason:             sampler.ReasonNoAnswer,
		MedianMilliseconds: 20,
	}
	blocked := newTarget("Internet.C", "", 0)
	blocked.Problem = "Internet.C has not been measured yet"
	blocked.Statistics = record.Statistics{Reason: sampler.ReasonBlocked, LossPercent: math.NaN(), MedianMilliseconds: math.NaN()}
	removed := newTarget("Internet.D", "192.0.2.4", 30, 0, 0, 0)
	removed.IsRemoved = true

	document := Diagnose(Facts{
		Window:  windowOfMinutes(3),
		Now:     now,
		Targets: []Target{router, silent, lossy, blocked, removed},
		Records: pinglog.SilenceHistory{
			Networks: []*pinglog.NetworkRecord{networkSince(secondsAgo(1000), home)},
			Silences: []*pinglog.SilenceRecord{newSilenceRecord("Internet.A", "192.0.2.1", secondsAgo(60), 0, home)},
		},
	})
	if document.Location != diagnosis.LocationProvider || len(document.Targets) != 4 || document.WindowStartUnixSeconds != now.Unix()-180 {
		t.Fatalf("the document is %+v, want a problem of the provider and four targets", document)
	}
	want := "Run `deriba hops Internet.A` to find the first router with a longer round-trip time or packet loss."
	if document.Advice[len(document.Advice)-1] != want {
		t.Errorf("the advice is %q, want %q at its end", document.Advice, want)
	}
	if !slices.Contains(document.Observations, "This computer blocked the pings to Internet.C.") {
		t.Errorf("the observations are %q, want the blocked pings", document.Observations)
	}
	got := document.Targets[1]
	if got.State != diagnosis.StateDown || got.Sent != 120 || got.Lost != 60 || *got.LossPercent != 50 || *got.Reason != "no_answer" || *got.Address != "192.0.2.1" {
		t.Errorf("the silent target is %+v, want one that is down at the end of the window, with the numbers of the whole window", got)
	}
	got = document.Targets[2]
	if got.State != diagnosis.StateLossy || *got.LossPercent != 20 || *got.IPVersion != 4 || got.Layer != diagnosis.LayerInternet {
		t.Errorf("the lossy target is %+v", got)
	}
	got = document.Targets[3]
	if got.State != diagnosis.StateUnknown || got.Address != nil || got.LossPercent != nil || got.Problem != blocked.Problem {
		t.Errorf("the blocked target is %+v", got)
	}
}

func TestDiagnoseExplainsAWindowWithoutMeasurements(t *testing.T) {
	marks := []timeline.Mark{
		{Kind: timeline.Asleep, StartUnixSeconds: now.Unix() - 86400, EndUnixSeconds: now.Unix() - 600},
		{Kind: timeline.NetworkChanged, StartUnixSeconds: now.Unix() - 500, EndUnixSeconds: now.Unix() - 500},
	}
	for range maximumDescribedPauses {
		marks = append(marks, timeline.Mark{Kind: timeline.DaemonNotRunning, StartUnixSeconds: now.Unix() - 300, EndUnixSeconds: now.Unix() - 60})
	}
	router := newTarget("Local.Router", "", 0)
	router.Statistics = record.Statistics{LossPercent: math.NaN()}
	document := Diagnose(Facts{
		Window:  windowOfMinutes(15),
		Now:     now,
		Targets: []Target{router},
		Marks:   marks,
	})
	if document.Location != diagnosis.LocationNotMeasured || len(document.Advice) != 0 || len(document.Marks) != len(marks) {
		t.Fatalf("the document is %+v, want a window without measurements", document)
	}
	if len(document.Explanation) != maximumDescribedPauses ||
		document.Explanation[0] != "The computer was asleep from 2026-12-19 18:30 to 2026-12-20 18:20." ||
		document.Explanation[1] != "The recorder was not running from 18:25:00 to 18:29:00." {
		t.Errorf("the explanation is %q", document.Explanation)
	}
}

func TestAnHourOfTheLinkCountsMoreThanAMinute(t *testing.T) {
	hour := LinkRow{
		Period:                outage.Period{StartUnixSeconds: secondsAgo(7200), EndUnixSeconds: secondsAgo(3600)},
		KnownMinutes:          59,
		ReceivedBitsPerSecond: 100,
		SignalDBm:             math.NaN(),
	}
	minute := LinkRow{
		Period:                outage.Period{StartUnixSeconds: secondsAgo(3600), EndUnixSeconds: secondsAgo(3540)},
		KnownMinutes:          1,
		ReceivedBitsPerSecond: 6100,
		SignalDBm:             -50,
	}
	connection := newConnection(Facts{Window: windowOfMinutes(120), Now: now, LinkRows: []LinkRow{hour, minute}})
	link := connection.linkDuring(connection.window, pinglog.NetworkDocument{})
	if link.ReceivedBitsPerSecond != 200 || link.SignalDBm != -50 {
		t.Errorf("the link is %+v, want the mean of 60 minutes and the only known signal", link)
	}
}

// The records of a computer include the losses of its network, but its archive does not. The server evaluates
// the records, and the computer itself evaluates the archive.
func TestTheLossesOfTheNetworkDoNotChangeTheLocation(t *testing.T) {
	home := network("en0", true, "192.168.1.1")
	outagesWith := func(networks ...*pinglog.NetworkRecord) OutagesDocument {
		return Outages(Facts{
			Window: windowOfMinutes(5),
			Now:    now,
			Targets: []Target{
				newTarget("Local.Router", "192.168.1.1", 3, 0, 100, 100, 100, 0),
				newTarget("Internet.A", "192.0.2.1", 12, 0, 100, 100, 100, 0),
			},
			Records: pinglog.SilenceHistory{
				Networks: networks,
				Silences: []*pinglog.SilenceRecord{
					newSilenceRecord("Local.Router", "192.168.1.1", secondsAgo(240), 180, home),
					newSilenceRecord("Internet.A", "192.0.2.1", secondsAgo(240), 180, home),
				},
			},
		})
	}
	fromArchive := outagesWith(networkSince(secondsAgo(1000), home))
	fromRecords := outagesWith(
		networkSince(secondsAgo(1000), home),
		networkSince(secondsAgo(241), pinglog.NetworkDocument{IsConnected: false}),
		networkSince(secondsAgo(61), home),
	)
	if len(fromArchive.Incidents) != 1 || !reflect.DeepEqual(fromRecords, fromArchive) {
		t.Errorf("got %+v with the records, want %+v", fromRecords.Incidents, fromArchive.Incidents)
	}
}

func TestTheLinkOfAPeriod(t *testing.T) {
	nan := math.NaN()
	row := func(startSecondsAgo float64, received float64, signal float64, tunnelShare float64) LinkRow {
		return LinkRow{
			KnownMinutes:          1,
			Period:                outage.Period{StartUnixSeconds: secondsAgo(startSecondsAgo), EndUnixSeconds: secondsAgo(startSecondsAgo - 60)},
			ReceivedBitsPerSecond: received,
			SentBitsPerSecond:     nan,
			SignalDBm:             signal,
			NoiseDBm:              signal - 20,
			TunnelShare:           tunnelShare,
		}
	}
	connection := newConnection(Facts{
		Window:   windowOfMinutes(3),
		Now:      now,
		LinkRows: []LinkRow{row(300, 5, -50, 0), row(240, 7, -50, 0), row(180, 100_000, -80, 1), row(120, nan, nan, nan), row(60, 300_000, -76, 0)},
	})
	link := connection.linkDuring(connection.window, pinglog.NetworkDocument{})
	if link.InterfaceName != "" || !link.IsWiFi || link.SignalDBm != -78 || link.NoiseDBm != -98 || link.ReceivedBitsPerSecond != 200_000 ||
		!math.IsNaN(link.SentBitsPerSecond) || !link.HasTunnel || link.HighestReceivedBitsPerSecond != 7 || !math.IsNaN(link.HighestSentBitsPerSecond) {
		t.Errorf("the link in an unknown network is %+v", link)
	}
	wired := network("en5", false, "192.168.1.1")
	wired.TunnelInterfaceNames = []string{"utun4"}
	link = connection.linkDuring(outage.Period{StartUnixSeconds: secondsAgo(60), EndUnixSeconds: secondsAgo(0)}, wired)
	if link.InterfaceName != "en5" || link.IsWiFi || link.HasTunnel || len(link.TunnelInterfaceNames) != 0 {
		t.Errorf("the link is %+v, want one without a tunnel, because the packets did not use it", link)
	}
	link = connection.linkDuring(outage.Period{StartUnixSeconds: secondsAgo(1000), EndUnixSeconds: secondsAgo(900)}, wired)
	if !link.HasTunnel || !slices.Equal(link.TunnelInterfaceNames, []string{"utun4"}) || !math.IsNaN(link.ReceivedBitsPerSecond) {
		t.Errorf("the link is %+v, want the tunnel of the network, because its rows are missing", link)
	}
}

func TestOutagesUsesTheNetworkOfThatTime(t *testing.T) {
	home, work := network("en0", true, "192.168.1.1"), network("en5", false, "10.0.0.1")
	// In the network at work, the address of the router at home belongs to another device or is unused.
	atHome := newTarget("Home.Router", "192.168.1.1", 3, 0, 0, 0, 100, 100, 100)
	atHome.Host = "fritz.box"
	gateway := newTarget("Local.Router", "192.168.1.1", 3, 0, 100, 0, 0, 100, 0)
	for index := range gateway.Rows[3:] {
		gateway.Rows[3+index].Address = "10.0.0.1"
	}
	internet := newTarget("Internet.A", "192.0.2.1", 12, 0, 100, 0, 0, 100, 0)
	var silences []*pinglog.SilenceRecord
	for _, target := range []Target{gateway, internet} {
		silences = append(silences,
			newSilenceRecord(target.TargetIdentifier, target.Rows[1].Address, secondsAgo(300), 60, home),
			newSilenceRecord(target.TargetIdentifier, target.Rows[4].Address, secondsAgo(120), 60, work))
	}
	silences = append(silences, newSilenceRecord("Home.Router", "192.168.1.1", secondsAgo(180), 0, work))
	document := Outages(Facts{
		Window:  windowOfMinutes(6),
		Now:     now,
		Targets: []Target{atHome, gateway, internet},
		Records: pinglog.SilenceHistory{
			Networks: []*pinglog.NetworkRecord{networkSince(secondsAgo(1000), home), networkSince(secondsAgo(180), work)},
			Silences: silences,
		},
	})
	if len(document.Incidents) != 2 {
		t.Fatalf("the incidents are %+v, want an outage at home and one at work", document.Incidents)
	}
	atWork := document.Incidents[1]
	if document.Incidents[0].Targets[0].Layer != diagnosis.LayerRouter || atWork.Targets[0].Layer != diagnosis.LayerLocalNetwork {
		t.Errorf("the router at home is in the layers %s and %s", document.Incidents[0].Targets[0].Layer, atWork.Targets[0].Layer)
	}
	if atWork.Location != diagnosis.LocationLocalNetwork || *atWork.Link.InterfaceName != "en5" || atWork.Link.GatewayAddresses[0] != "10.0.0.1" {
		t.Errorf("the outage at work is %+v, want a problem of the wired network", atWork)
	}
}

func TestOutagesWithoutATargetThatLostPingsOverTheWholePeriod(t *testing.T) {
	// Two of the three internet targets lose pings in each minute, but the average loss of each target is below
	// the limit of 5%.
	facts := Facts{
		Window: windowOfMinutes(3),
		Now:    now,
		Targets: []Target{
			newTarget("Local.Router", "192.168.1.1", 3, 0, 0, 0),
			newTarget("Internet.A", "192.0.2.1", 12, 6, 6, 0),
			newTarget("Internet.B", "192.0.2.2", 12, 6, 0, 6),
			newTarget("Internet.C", "192.0.2.3", 12, 0, 6, 6),
		},
	}
	document := Outages(facts)
	if len(document.Incidents) != 1 {
		t.Fatalf("the incidents are %+v, want one period of packet loss", document.Incidents)
	}
	incident := document.Incidents[0]
	if incident.Location != diagnosis.LocationUnknown || incident.DurationSeconds != 180 || incident.Targets[1].State != diagnosis.StateOK ||
		*incident.LossPercent != 4 || incident.Summary != "Your internet connection is slow or interrupted, but Deriba could not determine the cause." {
		t.Errorf("the packet loss is %+v", incident)
	}
	if !incident.IsOngoing {
		t.Error("the packet loss has ended, although it is in the latest minute")
	}
	facts.Now = now.Add(time.Hour)
	if Outages(facts).Incidents[0].IsOngoing {
		t.Error("the packet loss of a window in the past goes on")
	}
}

// TestThePackageDependsOnFactsAlone checks the imports of the package. If the rules required the files, the
// configuration or the probes of this computer, they could not evaluate the measurements of another one.
func TestThePackageDependsOnFactsAlone(t *testing.T) {
	imported := map[string]bool{}
	addInternalImports(t, "analysis", imported)
	for _, required := range []string{"diagnosis", "outage"} {
		if !imported[required] {
			t.Errorf("the test did not find the import of %s", required)
		}
	}
	for _, refused := range []string{"config", "history", "paths", "probe", "recorder"} {
		if imported[refused] {
			t.Errorf("the package imports %s, directly or through another package", refused)
		}
	}
}

// addInternalImports adds the names of the packages in go/internal that a package imports directly or
// indirectly.
func addInternalImports(t *testing.T, packageName string, imported map[string]bool) {
	t.Helper()
	fileNames, err := filepath.Glob(filepath.Join("..", packageName, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fileName := range fileNames {
		if strings.HasSuffix(fileName, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), fileName, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Imports {
			path, err := strconv.Unquote(declaration.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			importedName, isInternal := strings.CutPrefix(path, "deriba/internal/")
			if isInternal && !imported[importedName] {
				imported[importedName] = true
				addInternalImports(t, importedName, imported)
			}
		}
	}
}

func TestThePlaceForANotification(t *testing.T) {
	for _, testCase := range []struct {
		document DiagnoseDocument
		want     string
	}{
		{DiagnoseDocument{Location: diagnosis.LocationWiFi, Summary: "The problem is in your Wi-Fi connection."}, "The problem is in your Wi-Fi connection."},
		{DiagnoseDocument{Location: diagnosis.LocationOK, Summary: "Your internet connection is working."}, ""},
		{DiagnoseDocument{Location: diagnosis.LocationNotMeasured, Summary: "Not measured."}, ""},
		{DiagnoseDocument{Location: diagnosis.LocationUnknown, Cause: diagnosis.CauseRouterSilent, Summary: "Unknown."}, ""},
		{DiagnoseDocument{Location: diagnosis.LocationUnknown, Cause: diagnosis.CauseRouterHiddenByVPN, Summary: "The VPN hides it."}, "The VPN hides it."},
	} {
		if got := testCase.document.Place(); got != testCase.want {
			t.Errorf("the place of %s is %q, want %q", testCase.document.Location, got, testCase.want)
		}
	}
}
