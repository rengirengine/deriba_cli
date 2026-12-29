package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/config"
	"deriba/internal/pinglog"
)

// next returns the result of sampling.next. A nil number is sent as null.
func next(client *client, after *int64) NextRecords {
	client.t.Helper()
	return result[NextRecords](client, "sampling.next", map[string]any{"after": after})
}

// nextTargets requests records until it receives one that contains the targets. It returns their identifiers
// and the number of the record.
func nextTargets(client *client, after *int64) ([]string, *int64) {
	client.t.Helper()
	codec := pinglog.NewCodec()
	for {
		for _, text := range next(client, after).Records {
			record, err := codec.Decode(text)
			if err != nil {
				client.t.Fatal(err)
			}
			after = &record.RecordNumber
			if record.Kind != pinglog.KindTargets {
				continue
			}
			var identifiers []string
			for _, target := range record.Targets.Targets {
				identifiers = append(identifiers, target.TargetIdentifier)
			}
			return identifiers, after
		}
	}
}

func TestTheLoadedConfiguration(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write(`stepp = 3
sendmail = /bin/sh

*** Probes ***
+ TCPPing
port = 9
pace = fixed
+ Traceroute
interval = 2

*** Alerts ***
to = notification, |/bin/sh
from = deriba@example.org
+ anyloss
type = loss
pattern = >0%,*2*,>0%
edgetrigger = yes
comment = two losses

*** Targets ***
probe = TCPPing
alerts = anyloss
+ Local
++ One
host = 127.0.0.1
++ Two
host = localhost
probe = Traceroute
alertee = oncall@example.org
`)
	client := startServer(t)
	loaded := result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	if loaded.ConfigurationPath != configuration.path || !strings.Contains(string(loaded.Files[configuration.path]), "++ Two") {
		t.Errorf("got the path %s and the files %q", loaded.ConfigurationPath, loaded.Files)
	}
	if len(loaded.Warnings) != 1 || !strings.Contains(loaded.Warnings[0], "stepp") {
		t.Errorf("got the warnings %q", loaded.Warnings)
	}
	if loaded.Mail.Sender != "deriba@example.org" {
		t.Errorf("got the mail settings %+v", loaded.Mail)
	}
	if len(loaded.Targets) != 2 {
		t.Fatalf("got the targets %+v, want two", loaded.Targets)
	}
	one := loaded.Targets[0]
	if one.TargetIdentifier != "Local.One" || one.Host != "127.0.0.1" || one.ProbeType != "TCPPing" || one.ProbeName != "TCPPing" ||
		one.IntervalSeconds != 10 || one.RouteIntervalSeconds != nil || one.Settings["port"] != "9" {
		t.Errorf("got the target %+v", one)
	}
	two := loaded.Targets[1]
	wantAdditionalRecipients := []LoadedRecipient{{RecipientKind: "email", EmailAddress: "oncall@example.org"}}
	if two.TargetIdentifier != "Local.Two" || two.ProbeType != "Traceroute" || two.IntervalSeconds != 2 ||
		two.RouteIntervalSeconds == nil || *two.RouteIntervalSeconds != 5 ||
		!slices.Equal(two.AlertNames, []string{"anyloss"}) || !slices.Equal(two.AdditionalRecipients, wantAdditionalRecipients) {
		t.Errorf("got the target %+v", two)
	}
	if len(loaded.Alerts) != 1 {
		t.Fatalf("got the alerts %+v, want one", loaded.Alerts)
	}
	alert := loaded.Alerts[0]
	wantRecipients := []LoadedRecipient{{RecipientKind: "desktop_notification"}, {RecipientKind: "program", ProgramPath: "/bin/sh"}}
	if alert.AlertName != "anyloss" || alert.HistoryMinutesNeeded != 4 || !alert.EdgeTriggered || !reflect.DeepEqual(alert.RecipientList, wantRecipients) {
		t.Errorf("got the alert %+v", alert)
	}
}

// Empty lists must be encoded as [] instead of null.
func TestTheLoadedConfigurationWithoutTargets(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write("*** Targets ***\nprobe = ICMP\n")
	client := startServer(t)
	received := client.call("configuration.load", configuration.arguments())
	for _, want := range []string{`"targets":[]`, `"alerts":[]`, `"warnings":[]`} {
		if !strings.Contains(string(received.Result), want) {
			t.Errorf("the result is %s, want %s in it", received.Result, want)
		}
	}
}

// The daemon passes the files of the active configuration to a new worker, because the file on the disk may
// have become invalid.
func TestTheFilesOfAnEarlierLoad(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.writeTargets(localPort(t), "Office", "Home")
	client := startServer(t)
	loaded := result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	configuration.write("*** Targets ***\nprobe = Nope\n")
	client.requireError(KindConfigurationInvalid, "configuration.load", configuration.arguments())
	arguments := configuration.arguments()
	arguments["files"] = loaded.Files
	reloaded := result[LoadedConfiguration](client, "configuration.load", arguments)
	if len(reloaded.Targets) != 2 {
		t.Errorf("got the targets %+v, want both", reloaded.Targets)
	}
}

func TestAReloadContinuesWithTheNewTargets(t *testing.T) {
	configuration := newTestConfiguration(t)
	port := localPort(t)
	configuration.writeTargets(port, "Office", "Home")
	client := startServer(t)
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	targets, number := nextTargets(client, nil)
	if !reflect.DeepEqual(targets, []string{"Office", "Home"}) {
		t.Errorf("got the targets %v", targets)
	}

	// The current measurement must continue after each of these errors.
	configuration.write("*** Targets ***\nprobe = Nope\n")
	client.requireError(KindConfigurationInvalid, "configuration.load", configuration.arguments())
	elsewhere := newTestConfiguration(t)
	elsewhere.writeTargets(port, "Office")
	message := client.requireError(KindDataDirectoryChanged, "configuration.load", elsewhere.arguments())
	if !strings.Contains(message, configuration.dataDirectory) || !strings.Contains(message, elsewhere.dataDirectory) {
		t.Errorf("got the message %q, want both directories", message)
	}

	configuration.writeTargets(port, "Office", "School")
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	targets, numberAfterReload := nextTargets(client, number)
	if !reflect.DeepEqual(targets, []string{"Office", "School"}) || *numberAfterReload <= *number {
		t.Errorf("got the targets %v with the number %d after %d", targets, *numberAfterReload, *number)
	}
	// Without a number, the records begin with the current configuration.
	targets, sameNumber := nextTargets(client, nil)
	if !reflect.DeepEqual(targets, []string{"Office", "School"}) || *sameNumber != *numberAfterReload {
		t.Errorf("got the targets %v with the number %d, want %d", targets, *sameNumber, *numberAfterReload)
	}
}

func TestAQuestionWithoutANewRecord(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write("*** Targets ***\nprobe = ICMP\n")
	synctest.Test(t, func(t *testing.T) {
		client := startServer(t)
		result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
		_, number := nextTargets(client, nil)
		askedAt := time.Now()
		requestID := client.send("sampling.next", map[string]any{"after": number})
		// Other requests must receive their responses in the meantime.
		time.Sleep(recordPatience / 2)
		result[WorkerDescription](client, "worker.describe", nil)
		received := client.receive()
		if received.RequestID != requestID || string(received.Result) != `{"records":[],"records_are_missing":false,"problem":null}` {
			t.Errorf("got the response %+v with the result %s", received, received.Result)
		}
		if waited := time.Since(askedAt); waited != recordPatience {
			t.Errorf("the answer came after %v, want %v", waited, recordPatience)
		}
	})
}

func TestTheRecordsAfterAnUnknownNumber(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write("*** Targets ***\nprobe = ICMP\n")
	client := startServer(t)
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	number := time.Now().Add(time.Hour).UnixMilli()
	answer := next(client, &number)
	if !answer.RecordsAreMissing || len(answer.Records) == 0 {
		t.Errorf("got %d records, missing: %t", len(answer.Records), answer.RecordsAreMissing)
	}
}

// A new daemon does not have the number of a record. The JSON is the one that the daemon sends (see
// WorkerMessagesTests.cs).
func TestTheRecordsSinceATime(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write("*** Targets ***\nprobe = ICMP\n")
	now := time.Now()
	fileStarts := []time.Time{now.Add(-5 * time.Hour), now.Add(-80 * time.Minute), now.Add(-20 * time.Minute)}
	writer, _, err := pinglog.ContinueNewestFile(configuration.dataDirectory, nil)
	if err != nil {
		t.Fatal(err)
	}
	previousNumber := int64(0)
	for _, startedAt := range fileStarts {
		started := &pinglog.FileStartedRecord{
			RecordHeader:         pinglog.RecordHeader{Kind: pinglog.KindFileStarted},
			Format:               pinglog.FileFormat,
			UnixSeconds:          pinglog.UnixSeconds(startedAt),
			PreviousRecordNumber: previousNumber,
		}
		previousNumber = startedAt.UnixMilli()
		err = writer.StartFile(startedAt, pinglog.EncodeRecord(started, previousNumber).Text)
		if err != nil {
			t.Fatal(err)
		}
	}
	err = writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	client := startServer(t)
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	for _, testCase := range []struct {
		since time.Time
		want  time.Time
	}{
		{since: now.Add(-6 * time.Hour), want: fileStarts[0]},
		{since: now.Add(-81 * time.Minute), want: fileStarts[0]},
		{since: now.Add(-70 * time.Minute), want: fileStarts[1]},
		{since: now.Add(-10 * time.Minute), want: fileStarts[2]},
	} {
		arguments := json.RawMessage(fmt.Sprintf(`{"after":null,"since_unix_seconds":%d}`, testCase.since.Unix()))
		answer := result[NextRecords](client, "sampling.next", arguments)
		if len(answer.Records) == 0 || answer.RecordsAreMissing {
			t.Fatalf("got %d records since %v, missing: %t", len(answer.Records), testCase.since, answer.RecordsAreMissing)
		}
		first, err := pinglog.DecodeRecord(answer.Records[0])
		if err != nil {
			t.Fatal(err)
		}
		started, isFileStart := first.(*pinglog.FileStartedRecord)
		if !isFileStart || started.RecordNumber != testCase.want.UnixMilli() {
			t.Errorf("the records since %v begin with %s, want the file of %v", testCase.since, answer.Records[0], testCase.want)
		}
	}
}

// Two daemons can be configured with the same data directory by mistake.
func TestTheDataDirectoryOfAnotherWorker(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write("*** Targets ***\nprobe = ICMP\n")
	synctest.Test(t, func(t *testing.T) {
		first := startServer(t)
		result[LoadedConfiguration](first, "configuration.load", configuration.arguments())
		second := startServer(t)
		message := second.requireError(KindDataDirectoryLocked, "configuration.load", configuration.arguments())
		if !strings.Contains(message, configuration.dataDirectory) {
			t.Errorf("got the message %q, want the directory", message)
		}
		// The first worker releases the directory while the second one waits.
		requestID := second.send("configuration.load", configuration.arguments())
		time.Sleep(lockPatience / 2)
		if stopped := first.call("sampling.stop", nil); string(stopped.Result) != "{}" {
			t.Errorf("sampling.stop returned %+v", stopped)
		}
		received := second.receive()
		if received.RequestID != requestID || !received.Succeeded {
			t.Errorf("got the response %+v after the end of the first worker", received)
		}
		first.requireError(KindConfigurationNotLoaded, "sampling.next", map[string]any{"after": nil})
	})
}

func TestADataDirectoryThatCannotBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser can write into every directory")
	}
	configuration := newTestConfiguration(t)
	configuration.write("*** Targets ***\nprobe = ICMP\n")
	client := startServer(t)

	// The measurement must start even if the disk is not writable, because this can change later.
	pings := filepath.Join(configuration.dataDirectory, "pings")
	err := os.MkdirAll(pings, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	err = os.Chmod(pings, 0o500)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(pings, 0o700) })
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	answer := next(client, nil)
	if answer.Problem == nil || !strings.Contains(*answer.Problem, "permission denied") {
		t.Errorf("got the problem %v, want one about the permission", answer.Problem)
	}

	unusable := newTestConfiguration(t)
	unusable.write("*** Targets ***\nprobe = ICMP\n")
	err = os.WriteFile(unusable.dataDirectory, nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	other := startServer(t)
	other.requireError(KindDataDirectoryFailed, "configuration.load", unusable.arguments())
}

func TestTheEvaluationOfAlerts(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write(`*** Alerts ***
to = notification
+ loss
type = loss
pattern = >0%,>0%
+ slow
type = rtt
pattern = >100

*** Targets ***
probe = ICMP
alerts = loss, slow
`)
	client := startServer(t)
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	minute := func(number int, lossPercent any, medianMilliseconds any) map[string]any {
		return map[string]any{
			"start_unix_seconds":  1797919260 + 60*number,
			"measured_seconds":    60,
			"sent":                60,
			"lost":                30,
			"not_sent":            0,
			"loss_percent":        lossPercent,
			"median_milliseconds": medianMilliseconds,
		}
	}
	evaluations := result[AlertEvaluations](client, "alerts.evaluate", map[string]any{"evaluations": []map[string]any{
		{"alert_name": "loss", "complete_since_start": true, "minutes": []any{minute(0, 50, 12), minute(1, 50, 12)}},
		{"alert_name": "loss", "complete_since_start": true, "minutes": []any{minute(0, 50, 12), minute(2, 50, 12)}},
		{"alert_name": "loss", "complete_since_start": true, "minutes": []any{minute(0, 50, 12)}},
		{"alert_name": "slow", "complete_since_start": false, "minutes": []any{minute(0, 0, 120.5)}},
		{"alert_name": "slow", "complete_since_start": false, "minutes": []any{minute(0, nil, nil)}},
	}})
	want := []AlertEvaluation{
		{PatternMatches: true, PatternCouldMatchWithEarlierMinutes: true},
		{PatternCouldMatchWithEarlierMinutes: true},
		{},
		{PatternMatches: true, PatternCouldMatchWithEarlierMinutes: true},
		{},
	}
	if !reflect.DeepEqual(evaluations.Evaluations, want) {
		t.Errorf("got the evaluations\n%+v\nwant\n%+v", evaluations.Evaluations, want)
	}
	empty := client.call("alerts.evaluate", map[string]any{"evaluations": []any{}})
	if string(empty.Result) != `{"evaluations":[]}` {
		t.Errorf("got the result %s without a request", empty.Result)
	}
	message := client.requireError(KindInvalidArguments, "alerts.evaluate",
		map[string]any{"evaluations": []map[string]any{{"alert_name": "nope", "minutes": []any{}}}})
	if !strings.Contains(message, "loss, slow") {
		t.Errorf("got the message %q, want the names of the alerts", message)
	}
}

func TestThePlaceOfTheProblem(t *testing.T) {
	client := startServer(t)
	client.requireError(KindConfigurationNotLoaded, "problem.place", nil)
	configuration := newTestConfiguration(t)
	configuration.writeTargets(localPort(t), "Computer")
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	for _, testCase := range []struct {
		place string
		want  string
	}{
		{"The problem is in your Wi-Fi connection.", `{"place":"The problem is in your Wi-Fi connection."}`},
		{"", `{"place":null}`},
	} {
		client.server.DescribePlace = func(*config.Configuration) (string, error) { return testCase.place, nil }
		if got := string(client.call("problem.place", nil).Result); got != testCase.want {
			t.Errorf("got the result %s, want %s", got, testCase.want)
		}
	}
	client.server.DescribePlace = func(*config.Configuration) (string, error) { return "", errors.New("no such directory") }
	client.requireError(KindDataDirectoryFailed, "problem.place", nil)
}

// The records must have the same bytes as the lines of the log.
func TestTheRecordsAreThoseOfTheLog(t *testing.T) {
	configuration := newTestConfiguration(t)
	configuration.write("*** Targets ***\nprobe = ICMP\n")
	client := startServer(t)
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	received := client.call("sampling.next", map[string]any{"after": nil})
	var answer NextRecords
	err := json.Unmarshal(received.Result, &answer)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := pinglog.NewRecordReader(configuration.dataDirectory, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	records, _, err := reader.Read()
	if err != nil {
		t.Fatal(err)
	}
	for index, record := range records {
		if index >= len(answer.Records) || string(answer.Records[index]) != string(record.Text) {
			t.Fatalf("got the records %s, want %s at the index %d", answer.Records, record.Text, index)
		}
	}
}
