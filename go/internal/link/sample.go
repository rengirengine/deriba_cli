package link

// Sample describes the network interface of the computer during a period, such as a minute.
type Sample struct {
	// InterfaceName is the interface that connects the computer to its router, such as en0. It is empty if the
	// computer does not have a route to the internet or if the interface is unknown.
	InterfaceName string
	// TunnelInterfaceNames contains the point-to-point interfaces through which packets to the internet leave
	// the computer, for example those of a VPN.
	TunnelInterfaceNames []string
	// Throughput is the average rate of all programs on the computer during the period, including Deriba. It is
	// unknown if the counters of the interface cannot be read. If the interface changed during the period, it
	// covers the time since the change.
	Throughput Throughput
	// WiFi is the Wi-Fi connection at the end of the period. It is nil if the interface is not connected over
	// Wi-Fi or if the connection cannot be read.
	WiFi *WiFi
}
