package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"deriba/internal/history"
	"deriba/internal/record"
)

// explanationConfig covers every kind of origin, probes with and without a section, a group and a multihost
// target.
const explanationConfig = `*** Probes ***
+ TCPPing
interval = 20
timeout = 2

*** Alerts ***
to = notification
+ bigloss
type = loss
pattern = >50%

*** Targets ***
probe = TCPPing

+ Web
port = 8080
alerts = bigloss

++ A
host = a.example
pace = fixed

+ Path
probe = Traceroute
host = 192.0.2.1

+ Both
host = /Web/A /Path
`

func requireJSON(t *testing.T, value any, want string) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != want {
		t.Errorf("JSON:\n%s\nwant:\n%s", encoded, want)
	}
}

func settingNamed(t *testing.T, settings []ExplainedSetting, name string) ExplainedSetting {
	t.Helper()
	for _, setting := range settings {
		if setting.Name == name {
			return setting
		}
	}
	t.Fatalf("the explanation lacks the setting %s", name)
	return ExplainedSetting{}
}

func TestExplanationNamesTheOriginOfEachValue(t *testing.T) {
	c := parse(t, explanationConfig)
	explanation := c.Explanation(target(t, c, "Web.A"))
	requireJSON(t, explanation.Settings, `[`+
		`{"name":"host","value":"a.example","unit":"","origin":{"kind":"set_here","section":null,"position":{"file":"test.conf","line":20},"description":"set in the target section"}},`+
		`{"name":"probe","value":"TCPPing","unit":"","origin":{"kind":"inherited","section":"*** Targets ***","position":{"file":"test.conf","line":13},"description":"inherited from the section *** Targets ***"}},`+
		`{"name":"title","value":"A","unit":"","origin":{"kind":"default","section":null,"position":null,"description":"default: the name of the section"}},`+
		`{"name":"alerts","value":"bigloss","unit":"","origin":{"kind":"inherited","section":"Web","position":{"file":"test.conf","line":17},"description":"inherited from the section Web"}},`+
		`{"name":"pace","value":"fixed","unit":"","origin":{"kind":"set_here","section":null,"position":{"file":"test.conf","line":21},"description":"set in the target section"}},`+
		`{"name":"port","value":"8080","unit":"","origin":{"kind":"inherited","section":"Web","position":{"file":"test.conf","line":16},"description":"inherited from the section Web"}}]`)

	settings := explanation.Probe.Settings
	requireJSON(t, []ExplainedSetting{settings[0], settings[1], settingNamed(t, settings, "port")}, `[`+
		`{"name":"interval","value":"20","unit":"seconds","origin":{"kind":"set_here","section":null,"position":{"file":"test.conf","line":3},"description":"set in the probe section"}},`+
		`{"name":"pace","value":"fixed","unit":"","origin":{"kind":"target","section":null,"position":null,"description":"set for the target"}},`+
		`{"name":"port","value":"8080","unit":"","origin":{"kind":"target","section":null,"position":null,"description":"set for the target"}}]`)
	requireJSON(t, explanation.Probe.Position, `{"file":"test.conf","line":2}`)
	requireJSON(t, explanation.Storage, `{"data_file_path":"/default/data/history/targets/Web.A.history","hop_directory":null,"kept_data":[`+
		`{"resolution_seconds":null,"kept_seconds":604800,"description":"individual pings for 7 days"},`+
		`{"resolution_seconds":60,"kept_seconds":7776000,"description":"statistics per minute for 90 days"},`+
		`{"resolution_seconds":3600,"kept_seconds":157680000,"description":"statistics per hour for 5 years"}]}`)
	requireJSON(t, explanation.Alerts, `[{"alert_name":"bigloss","alert_type":"loss","pattern":"\u003e50%",`+
		`"pattern_explanation":"The pattern matches if the packet loss is higher than 50% in the latest minute."}]`)
}

func TestExplanationOfAProbeWithoutASection(t *testing.T) {
	c := parse(t, explanationConfig)
	explanation := c.Explanation(target(t, c, "Path"))
	if explanation.Probe.ProbeName != "Traceroute" || explanation.Probe.Position != nil {
		t.Errorf("probe %s at %v, want Traceroute without a position", explanation.Probe.ProbeName, explanation.Probe.Position)
	}
	requireJSON(t, explanation.Probe.Settings[:3], `[`+
		`{"name":"interval","value":"1","unit":"seconds","origin":{"kind":"default","section":null,"position":null,"description":"default: the usual interval of Traceroute probes"}},`+
		`{"name":"routeinterval","value":"5","unit":"seconds","origin":{"kind":"default","section":null,"position":null,`+
		`"description":"default: many routers respond only to a limited number of pings per second"}},`+
		`{"name":"pace","value":"automatic","unit":"","origin":{"kind":"default","section":null,"position":null,`+
		`"description":"default: an interval of 5 seconds on battery power and in Low Power Mode"}}]`)
	if hopDirectory := explanation.Storage.HopDirectory; hopDirectory == nil || *hopDirectory != "/default/data/history/routers/Path" {
		t.Errorf("hop directory %v, want /default/data/history/routers/Path", hopDirectory)
	}
	requireJSON(t, explanation.Alerts, `[]`)
}

// The first line of a history file states how many minute and hour rows the file keeps.
func TestExplanationKnowsForHowLongTheHistoryIsKept(t *testing.T) {
	c, err := Parse("test.conf", []byte(explanationConfig), LoadOptions{DefaultDataDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	explanation := c.Explanation(target(t, c, "Path"))
	minute := record.Minute{
		StartedAt: time.Unix(1_700_000_040, 0),
		Targets: []record.TargetMinute{{
			TargetIdentifier: "Path",
			Statistics:       record.Statistics{Sent: 60, Lost: 60},
			Routers:          []record.RouterMinute{{HopNumber: 1, Statistics: record.Statistics{Sent: 12}}},
		}},
	}
	err = history.NewStore(c.General.DataDirectory, nil).WriteMinutes(minute)
	if err != nil {
		t.Fatal(err)
	}
	rowCounts := func(path string) (minuteRows int64, hourRows int64) {
		t.Helper()
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var header struct {
			MinuteRows int64 `json:"minute_rows"`
			HourRows   int64 `json:"hour_rows"`
		}
		firstLine, _, _ := bytes.Cut(content, []byte("\n"))
		err = json.Unmarshal(firstLine, &header)
		if err != nil {
			t.Fatal(err)
		}
		return header.MinuteRows, header.HourRows
	}
	minuteRows, hourRows := rowCounts(explanation.Storage.DataFilePath)
	keptData := explanation.Storage.KeptData
	if minuteRows*60 != keptData[1].KeptSeconds || hourRows*3600 != keptData[2].KeptSeconds {
		t.Errorf("the file has %d minutes and %d hours, but the explanation says %+v", minuteRows, hourRows, keptData)
	}
	const minutesIn30Days = 30 * 24 * 60
	routerMinutes, _ := rowCounts(filepath.Join(*explanation.Storage.HopDirectory, "01.history"))
	if routerMinutes != minutesIn30Days {
		t.Errorf("the file of a router has %d minutes, want %d", routerMinutes, minutesIn30Days)
	}
}

func TestExplanationOfATargetThatIsNotMeasured(t *testing.T) {
	c := parse(t, explanationConfig)
	for identifier, wantMembers := range map[string]string{"Web": `[]`, "Both": `["Web.A","Path"]`} {
		explanation := c.Explanation(target(t, c, identifier))
		if explanation.IsMeasured || explanation.Probe != nil || explanation.Storage != nil {
			t.Errorf("%s is not measured, so it does not have a probe or a file: %+v", identifier, explanation)
		}
		requireJSON(t, explanation.MemberTargetIdentifiers, wantMembers)
		requireJSON(t, explanation.Alerts, `[]`)
	}
}

func TestErrorKeepsTheWarningsApart(t *testing.T) {
	err := parseError(t, "*** General ***\nstepp = 3\n*** Targets ***\nprobe = ICPM\n+ A\nhost = 192.0.2.1\n", LoadOptions{})
	var configurationError *Error
	if !errors.As(err, &configurationError) || len(configurationError.Errors) != 1 || len(configurationError.Warnings) != 1 {
		t.Fatalf("error %#v, want one error and one warning", err)
	}
	want := configurationError.Errors[0].String() + "\nwarning: test.conf:2: unknown setting \"stepp\" in the section General. Deriba ignores this line"
	if err.Error() != want {
		t.Errorf("error text:\n%v\nwant:\n%s", err, want)
	}
}
