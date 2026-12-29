package monitor

// This file reads the state of the computer: its network, its Wi-Fi connection and its power source.

import (
	"time"

	"deriba/internal/minute"
	"deriba/internal/pinglog"
	"deriba/internal/probe"
)

// changeNetwork switches the link meter to the new network and returns the details of the network for the
// log.
func (loop *loop) changeNetwork(network probe.NetworkDescription, now time.Time) pinglog.NetworkDocument {
	document := pinglog.NetworkDocument{
		GatewayAddresses:     []string{},
		TunnelInterfaceNames: append([]string{}, network.PointToPointInterfaces()...),
		Description:          network.Summary(),
	}
	for _, ipVersion := range []probe.IPVersionDescription{network.IPv4, network.IPv6} {
		if ipVersion.ReachesInternet {
			document.IsConnected = true
		}
		if ipVersion.Gateway.IP != nil {
			document.GatewayAddresses = append(document.GatewayAddresses, ipVersion.Gateway.String())
		}
	}
	interfaceName := network.LinkInterfaceName()
	loop.meter.changeLink(interfaceName, document.TunnelInterfaceNames, now)
	isWiFi := loop.readComputer()
	if interfaceName != "" {
		document.InterfaceName = &interfaceName
		document.IsWiFi = isWiFi
	}
	return document
}

// readComputerOncePerMinute reads the computer in the second half of each minute, so that the Wi-Fi values
// describe the end of the minute.
func (loop *loop) readComputerOncePerMinute(now time.Time) {
	minuteStartedAt := now.Truncate(minute.Length())
	isSecondHalf := now.Sub(minuteStartedAt) >= minute.Length()/2
	if isSecondHalf && !minuteStartedAt.Equal(loop.computerReadIn) {
		loop.computerReadIn = minuteStartedAt
		loop.readComputer()
	}
}

// readComputer updates the Wi-Fi connection and the energy-saving state of the sampling. It returns true for
// a Wi-Fi interface and nil if the type is unknown.
func (loop *loop) readComputer() *bool {
	// The error is not reported here, because it would recur every minute. `deriba link` reports it. In this
	// case, the values are nil.
	reading, _ := loop.system.readComputer(loop.readingContext, loop.meter.interfaceName)
	loop.meter.wifi = reading.WiFi
	if reading.IsSavingEnergy != nil && *reading.IsSavingEnergy != loop.isSaving {
		loop.isSaving = *reading.IsSavingEnergy
		loop.running.SetSaving(loop.isSaving)
	}
	return reading.IsWiFiInterface
}
