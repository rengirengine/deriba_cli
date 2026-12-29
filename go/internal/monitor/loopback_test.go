package monitor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"deriba/internal/config"
	"deriba/internal/pinglog"
	"deriba/internal/sampler"
)

const loopbackConfiguration = `*** Probes ***
+ ICMP
interval = 2
+ Traceroute
routeinterval = 10

*** Targets ***
probe = ICMP
+ Computer
title = This computer
host = 127.0.0.1
+ Route
probe = Traceroute
host = localhost
`

func TestThePlanOfAConfiguration(t *testing.T) {
	configuration, err := config.Parse("config", []byte(loopbackConfiguration), config.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	targets := NewPlan(configuration).Targets
	if len(targets) != 2 {
		t.Fatalf("the targets are %+v, want 2", targets)
	}
	computer := targets[0]
	if computer.Title != "This computer" || computer.ProbeType != "ICMP" || computer.IntervalSeconds != 2 || computer.RouteIntervalSeconds != nil || *computer.IPVersion != 4 {
		t.Errorf("the first target is %+v", computer)
	}
	route := targets[1]
	if route.Host != "localhost" || route.IntervalSeconds != 1 || *route.RouteIntervalSeconds != 10 {
		t.Errorf("the second target is %+v", route)
	}
}

// This test sends real pings to the local computer.
func TestAMonitorMeasuresThisComputer(t *testing.T) {
	configuration, err := config.Parse("config", []byte(loopbackConfiguration), config.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	monitor, err := Open(context.Background(), Options{DataDirectory: directory, RetroVersion: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	defer closeMonitor(t, monitor)
	switchTo(t, monitor, NewPlan(configuration))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for len(recordsOf[*pinglog.NetworkRecord](recordsOfPlan(t, monitor))) == 0 {
		if ctx.Err() != nil {
			t.Fatal("the monitor does not record the network")
		}
		time.Sleep(20 * time.Millisecond)
	}
	closeMonitor(t, monitor)
	files, err := filepath.Glob(filepath.Join(directory, "pings", "*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the files of the log are %v, error %v", files, err)
	}
	content, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	answered := map[string]string{}
	codec := pinglog.NewCodec()
	for line := range bytes.Lines(content) {
		decoded, err := codec.Decode(line)
		if err != nil {
			continue
		}
		for _, observation := range decoded.Observations {
			ping, isPing := observation.(sampler.Ping)
			if isPing && ping.Outcome == sampler.OutcomeAnswered {
				answered[ping.TargetIdentifier] = ping.Address
			}
		}
	}
	if answered["Computer"] != "127.0.0.1" || answered["Route"] != "127.0.0.1" {
		t.Errorf("the log contains the answers of %v, want both targets:\n%s", answered, content)
	}
}
