package main

import (
	"context"
	"fmt"
	"math"
	"time"

	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/textfmt"
)

// linkFollowLine is one line of `deriba link --follow --json`. Its fields are sorted by their JSON names. The
// interface and the rates are null if the link is unknown. The signal and its strength are null if the link
// is not a Wi-Fi connection.
type linkFollowLine struct {
	InterfaceName         *string              `json:"interface_name"`
	OccurredAtUnixSeconds int64                `json:"occurred_at_unix_seconds"`
	ReceivedBitsPerSecond *float64             `json:"received_bits_per_second"`
	SentBitsPerSecond     *float64             `json:"sent_bits_per_second"`
	SignalDBm             *float64             `json:"signal_dbm"`
	SignalStrength        *link.SignalStrength `json:"signal_strength"`
}

// linkFollower is the state of `deriba link --follow`.
type linkFollower struct {
	wifiProgram string
	// meter measures the traffic of the link. It is nil while the link is unknown, and after its counters could
	// not be read.
	meter *link.Meter
	// signalDBm is the latest signal of the Wi-Fi connection, or NaN.
	signalDBm      float64
	signalStrength link.SignalStrength
}

// followLink prints the traffic of the link at every linkFollowInterval until stop is closed. The command
// passes nil, so it runs until it is interrupted. It fails if the counters of the link cannot be read on this
// system.
func followLink(invocation *invocation, options linkOptions, stop <-chan struct{}) int {
	follower := &linkFollower{wifiProgram: invocation.paths.WiFiProgram.Path, signalDBm: math.NaN()}
	err := follower.refresh()
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if !options.outputJSON {
		fmt.Fprintln(invocation.stdout, "Deriba is measuring the traffic of all programs on this computer every second. Press Ctrl-C to end the measurement.")
	}
	ticker := time.NewTicker(linkFollowInterval)
	defer ticker.Stop()
	for tick := 1; ; tick++ {
		select {
		case <-stop:
			return exitSuccess
		case <-ticker.C:
		}
		printLinkFollowLine(invocation, follower.read(), options.outputJSON)
		if tick%linkFollowRefreshTicks == 0 {
			err = follower.refresh()
			if err != nil {
				return printFailure(invocation, "%v", err)
			}
		}
	}
}

// refresh reads the interface of the link and its Wi-Fi signal. If the link uses another interface than
// before, it starts a new meter. It returns an error if the counters of the link cannot be read.
func (follower *linkFollower) refresh() error {
	report := readLink(context.Background(), 0, follower.wifiProgram)
	follower.signalDBm = math.NaN()
	follower.signalStrength = ""
	if wifi := report.Sample.WiFi; wifi != nil {
		follower.signalDBm = wifi.SignalDBm
		follower.signalStrength = link.StrengthOfSignal(wifi.SignalDBm, wifi.NoiseDBm)
	}
	interfaceName := report.Sample.InterfaceName
	if interfaceName == "" {
		follower.meter = nil
		return nil
	}
	if follower.meter != nil && follower.meter.InterfaceName() == interfaceName {
		return nil
	}
	meter, err := newLinkMeter(interfaceName)
	if err != nil {
		return fmt.Errorf("cannot read the traffic of %s: %w", interfaceName, err)
	}
	follower.meter = meter
	return nil
}

// read returns the traffic since the previous line. The rates are null while the link is unknown, and if its
// counters could not be read.
func (follower *linkFollower) read() linkFollowLine {
	line := linkFollowLine{
		OccurredAtUnixSeconds: time.Now().Unix(),
		SignalDBm:             jsonvalue.NullWhenNotFinite(follower.signalDBm),
		SignalStrength:        follower.signalStrength.Document(),
	}
	if follower.meter == nil {
		return line
	}
	line.InterfaceName = jsonvalue.NullWhenZero(follower.meter.InterfaceName())
	throughput, err := follower.meter.Read()
	if err != nil {
		// The interface can disappear between two calls of refresh. The next call finds the new link.
		follower.meter = nil
		return line
	}
	line.ReceivedBitsPerSecond = jsonvalue.RoundedOrNull(throughput.ReceivedBitsPerSecond)
	line.SentBitsPerSecond = jsonvalue.RoundedOrNull(throughput.SentBitsPerSecond)
	return line
}

func printLinkFollowLine(invocation *invocation, line linkFollowLine, outputJSON bool) {
	if outputJSON {
		printJSONLine(invocation, line)
		return
	}
	clock := time.Unix(line.OccurredAtUnixSeconds, 0).Local().Format("15:04:05")
	if line.InterfaceName == nil {
		fmt.Fprintf(invocation.stdout, "%s  Deriba could not examine the link to the router.\n", clock)
		return
	}
	text := fmt.Sprintf("%s  %s  received %11s  sent %11s", clock, *line.InterfaceName,
		textfmt.BitRate(jsonvalue.NaNWhenNull(line.ReceivedBitsPerSecond)), textfmt.BitRate(jsonvalue.NaNWhenNull(line.SentBitsPerSecond)))
	if line.SignalDBm != nil {
		text += fmt.Sprintf("  signal %.0f dBm (%s)", *line.SignalDBm, *line.SignalStrength)
	}
	fmt.Fprintln(invocation.stdout, text)
}
