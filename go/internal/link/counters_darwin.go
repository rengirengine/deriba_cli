package link

import (
	"encoding/binary"
	"fmt"
	"net"
	"syscall"

	"golang.org/x/net/route"
)

// These constants describe the interface list of the routing sysctl (NET_RT_IFLIST2) in the headers
// net/route.h and net/if.h of macOS. Its RTM_IFINFO2 messages are if_msghdr2 structures, whose statistics are
// an if_data64 structure.
//
// The counters have 64 bits. However, programs that are not part of macOS receive only the lowest 32 bits,
// and macOS rounds the bytes down to a multiple of 1024. The byte counters therefore restart at zero after
// every 4 GiB. ThroughputBetween takes these restarts into account.
const (
	interfaceListWithStatistics = 6    // NET_RT_IFLIST2
	interfaceStatisticsMessage  = 0x12 // RTM_IFINFO2
	// The offsets are relative to the start of an if_msghdr2 structure.
	messageTypeOffset     = 3   // ifm_type
	interfaceIndexOffset  = 12  // ifm_index
	receivedPacketsOffset = 56  // ifm_data.ifi_ipackets
	sentPacketsOffset     = 72  // ifm_data.ifi_opackets
	receivedBytesOffset   = 96  // ifm_data.ifi_ibytes
	sentBytesOffset       = 104 // ifm_data.ifi_obytes
	// statisticsMessageBytes is the size of an if_msghdr2 structure up to the end of ifi_obytes.
	statisticsMessageBytes = 112
)

func ReadCounters(interfaceName string) (Counters, error) {
	networkInterface, err := net.InterfaceByName(interfaceName)
	if err != nil {
		return Counters{}, fmt.Errorf("Deriba did not find the network interface %s: %w", interfaceName, err)
	}
	interfaceList, err := route.FetchRIB(syscall.AF_UNSPEC, route.RIBType(interfaceListWithStatistics), networkInterface.Index)
	if err != nil {
		return Counters{}, fmt.Errorf("Deriba cannot read the data traffic of the network interface %s: %w", interfaceName, err)
	}
	counters, found := parseInterfaceCounters(interfaceList, networkInterface.Index)
	if !found {
		return Counters{}, fmt.Errorf("macOS did not return the data traffic of the network interface %s", interfaceName)
	}
	return counters, nil
}

// parseInterfaceCounters searches an interface list of the routing sysctl for the counters of the interface
// with this index. Each message starts with its length in 2 bytes. The numbers are little-endian on all
// processors that macOS supports.
func parseInterfaceCounters(interfaceList []byte, interfaceIndex int) (Counters, bool) {
	for len(interfaceList) >= 4 {
		messageBytes := int(binary.LittleEndian.Uint16(interfaceList))
		if messageBytes < 4 || messageBytes > len(interfaceList) {
			return Counters{}, false
		}
		message := interfaceList[:messageBytes]
		interfaceList = interfaceList[messageBytes:]
		if message[messageTypeOffset] != interfaceStatisticsMessage || len(message) < statisticsMessageBytes {
			continue
		}
		if int(binary.LittleEndian.Uint16(message[interfaceIndexOffset:])) != interfaceIndex {
			continue
		}
		counters := Counters{
			ReceivedBytes:   binary.LittleEndian.Uint64(message[receivedBytesOffset:]),
			SentBytes:       binary.LittleEndian.Uint64(message[sentBytesOffset:]),
			ReceivedPackets: binary.LittleEndian.Uint64(message[receivedPacketsOffset:]),
			SentPackets:     binary.LittleEndian.Uint64(message[sentPacketsOffset:]),
		}
		return counters, true
	}
	return Counters{}, false
}
