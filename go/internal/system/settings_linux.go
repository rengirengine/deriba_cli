package system

import (
	"net"
	"os"
	"strings"

	"deriba/internal/probe"
)

// readSettingsOfLinux reads the settings from system files. It omits settings that only repairs require,
// because Deriba gives only advice on Linux.
func readSettingsOfLinux() (Settings, bool) {
	settings := Settings{NameServers: nameServersOfLinux()}
	routes, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return settings, true
	}
	interfaceName, router := probe.DefaultRouteFromProcNetRoute(string(routes))
	if router == nil {
		return settings, true
	}
	settings.Device, settings.Service, settings.Router = interfaceName, interfaceName, router.String()
	_, err = os.Stat("/sys/class/net/" + settings.Device + "/wireless")
	if err == nil {
		settings.WiFiDevice, settings.WiFiIsOn = settings.Device, true
	}
	device, err := net.InterfaceByName(settings.Device)
	if err != nil {
		return settings, true
	}
	addresses, err := device.Addrs()
	if err != nil {
		return settings, true
	}
	for _, address := range addresses {
		network, isNetwork := address.(*net.IPNet)
		if isNetwork && network.IP.To4() != nil {
			settings.Address = network.IP.String()
		}
	}
	return settings, true
}

// resolvedAddress is the local address of systemd-resolved, which stores the actual DNS servers in another
// file.
const resolvedAddress = "127.0.0.53"

func nameServersOfLinux() []string {
	for _, path := range []string{"/etc/resolv.conf", "/run/systemd/resolve/resolv.conf"} {
		text, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		servers := parseResolvConf(string(text))
		if len(servers) > 0 && !strings.HasPrefix(servers[0], resolvedAddress) {
			return servers
		}
	}
	return nil
}
