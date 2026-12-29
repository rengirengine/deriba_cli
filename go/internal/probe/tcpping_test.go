package probe

import (
	"errors"
	"net"
	"testing"
	"time"

	"deriba/internal/sampler"
)

func TestTCPPingChecksItsProbeSectionLikeDNSAndCurl(t *testing.T) {
	for _, probeType := range []string{"TCPPing", "DNS", "Curl"} {
		err := ValidateSettings(probeType, Settings{"timeout": "soon"}, nil)
		if err == nil {
			t.Errorf("%s without targets: an invalid timeout in the probe section is accepted", probeType)
		}
		err = ValidateSettings(probeType, Settings{"timeout": "soon"}, []Target{{Identifier: "a", Host: "127.0.0.1"}})
		var settingError *SettingError
		if !errors.As(err, &settingError) || settingError.TargetIdentifier != "" {
			t.Errorf("%s: err = %#v, want a setting error about the probe section, not about target a", probeType, err)
		}
	}
}

func TestTCPPingOpenAndClosedPorts(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go acceptConnections(listener)
	openPort := portOf(listener.Addr())
	unusedPort := closedPort(t)

	measurement := run(t, MeasurementRequest{
		ProbeType:     "TCPPing",
		PingCount:     4,
		ProbeSettings: Settings{"timeout": "1"},
		Targets: []Target{
			{Identifier: "Open", Host: "127.0.0.1", Settings: Settings{"port": openPort}},
			{Identifier: "Closed", Host: "127.0.0.1", Settings: Settings{"port": unusedPort}},
		},
	})
	requireAllAnswered(t, measurement.Targets[0], 500*time.Millisecond)
	requireAddress(t, measurement.Targets[0], "127.0.0.1")
	// A refused connection counts as sent and lost.
	for _, ping := range measurement.Targets[1].Pings {
		if ping.Outcome != sampler.OutcomeLost || ping.Reason != sampler.ReasonRefused {
			t.Fatalf("the closed port: got %+v, want a refused connection", ping)
		}
	}
	requireAddress(t, measurement.Targets[1], "127.0.0.1")
	requireMessage(t, measurement.Targets[1], "connect to 127.0.0.1:"+unusedPort)
	requireMessage(t, measurement.Targets[1], "refused")
}
