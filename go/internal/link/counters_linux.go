package link

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// interfaceDirectory contains a directory for each network interface. Tests replace it.
var interfaceDirectory = "/sys/class/net"

// ReadCounters reads the files in /sys/class/net/INTERFACE/statistics.
func ReadCounters(interfaceName string) (Counters, error) {
	if !isInterfaceName(interfaceName) {
		return Counters{}, fmt.Errorf("%q is not the name of a network interface", interfaceName)
	}
	statisticsDirectory := filepath.Join(interfaceDirectory, interfaceName, "statistics")
	var counters Counters
	files := []counterFile{
		{name: "rx_bytes", counter: &counters.ReceivedBytes},
		{name: "tx_bytes", counter: &counters.SentBytes},
		{name: "rx_packets", counter: &counters.ReceivedPackets},
		{name: "tx_packets", counter: &counters.SentPackets},
	}
	for _, file := range files {
		count, err := readCounterFile(filepath.Join(statisticsDirectory, file.name))
		if err != nil {
			return Counters{}, err
		}
		*file.counter = count
	}
	return counters, nil
}

type counterFile struct {
	name    string
	counter *uint64
}

// isInterfaceName rejects names that would lead to a path outside the directory of the interface.
func isInterfaceName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

func readCounterFile(path string) (uint64, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("Deriba cannot read the data traffic from %s: %w", path, err)
	}
	count, err := strconv.ParseUint(strings.TrimSpace(string(content)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("Deriba cannot read the data traffic from %s: %w", path, err)
	}
	return count, nil
}
