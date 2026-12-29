package probe

// This file does not have a build tag, so that the tests of the parser run on every operating system.

import (
	"encoding/binary"
	"net"
	"strconv"
	"strings"
)

// DefaultRouteFromProcNetRoute returns the interface and the gateway of the default route with the lowest
// metric in /proc/net/route. If there is none, the interface is empty and the gateway is nil. The file
// contains the addresses as hexadecimal numbers in the byte order of the computer.
func DefaultRouteFromProcNetRoute(table string) (interfaceName string, gateway net.IP) {
	lowestMetric := 0
	for line := range strings.SplitSeq(table, "\n") {
		// The columns are Iface, Destination, Gateway, Flags, RefCnt, Use, Metric, Mask and a few more.
		fields := strings.Fields(line)
		isDefaultRoute := len(fields) >= 8 && fields[1] == "00000000" && fields[7] == "00000000"
		if !isDefaultRoute {
			continue
		}
		address, addressError := strconv.ParseUint(fields[2], 16, 32)
		metric, metricError := strconv.Atoi(fields[6])
		// The gateway 00000000 stands for a default route without a gateway, for example into a VPN tunnel.
		if addressError != nil || metricError != nil || address == 0 {
			continue
		}
		if gateway == nil || metric < lowestMetric {
			interfaceName = fields[0]
			gateway = net.IP(binary.NativeEndian.AppendUint32(nil, uint32(address)))
			lowestMetric = metric
		}
	}
	return interfaceName, gateway
}
