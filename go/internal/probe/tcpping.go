package probe

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"
)

func tcpPingProbeType() probeType {
	return probeType{
		description: TypeDescription{
			Type:    "TCPPing",
			Summary: "Measures the time to open a TCP connection to the target. The probe resolves the host name before the timing starts.",
			Settings: []SettingDescription{
				checkTimeoutDescription("5"),
				{Name: "port", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "80", Meaning: "TCP port to which the probe connects."},
			},
			DefaultInterval: 10 * time.Second,
		},
		method:     "Deriba opened a TCP connection for each ping.",
		readTarget: readTCPTarget,
	}
}

func readTCPTarget(settings Settings, host string) (*samplingTarget, error) {
	timeout, err := settings.timeout(5, 300)
	if err != nil {
		return nil, err
	}
	port, err := settings.integer("port", 80, 1, 65535)
	if err != nil {
		return nil, err
	}
	target := &samplingTarget{
		lookupHost: host,
		timeout:    timeout,
		check: func(ctx context.Context, address net.IPAddr, _ *networkFacts) (time.Duration, string, error) {
			roundTripTime, err := timeTCPConnection(ctx, serviceAddress(address, port))
			return roundTripTime, "", err
		},
	}
	return target, nil
}

func serviceAddress(address net.IPAddr, port int) string {
	return net.JoinHostPort(address.String(), strconv.Itoa(port))
}

// timeTCPConnection measures the time to complete the TCP handshake.
func timeTCPConnection(ctx context.Context, hostAndPort string) (time.Duration, error) {
	var dialer net.Dialer
	startedAt := time.Now()
	connection, err := dialer.DialContext(ctx, "tcp", hostAndPort)
	elapsed := time.Since(startedAt)
	if err != nil {
		return 0, fmt.Errorf("cannot connect to %s: %w", hostAndPort, err)
	}
	_ = connection.Close()
	return elapsed, nil
}
