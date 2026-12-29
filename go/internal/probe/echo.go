package probe

// ICMP and ICMPv6 send echo requests only to the targets, as ping does. Traceroute and Traceroute6 also
// measure the routers along the path to each target, as mtr does.

import (
	"fmt"
	"net"
	"time"

	"deriba/internal/icmp"
)

type echoSettings struct {
	ipVersion int
	// followsNetwork is true for ipversion = auto.
	followsNetwork bool
	payloadBytes   int
	typeOfService  int
	sourceAddress  string
	socketKind     icmp.SocketKind
	maximumHops    int
}

func icmpProbeType(name string, ipVersion int) probeType {
	return probeType{
		description: TypeDescription{
			Type:            name,
			Summary:         fmt.Sprintf("Sends ICMPv%d echo requests (pings) to the target, as `ping` does, and records the round-trip times of the responses and the lost pings.", ipVersion),
			IPVersion:       ipVersion,
			Settings:        echoSettingDescriptions(ipVersion),
			DefaultInterval: time.Second,
		},
		readTarget: func(settings Settings, host string) (*samplingTarget, error) {
			return readEchoTarget(ipVersion, settings, host)
		},
	}
}

func tracerouteProbeType(name string, ipVersion int) probeType {
	limitation := "limits the time to live"
	if ipVersion == 6 {
		limitation = "reduces the hop limit"
	}
	settings := echoSettingDescriptions(ipVersion)
	settings = append(settings, SettingDescription{
		Name:         "maxhops",
		DefaultValue: "30",
		Meaning:      "Largest number of hops at which the probe measures the routers along the path, from 1 to 64.",
	})
	return probeType{
		description: TypeDescription{
			Type: name,
			Summary: fmt.Sprintf("Records the IP addresses of all responding routers along the path to the target, the round-trip times to the routers and changes to the route. The probe sends ICMPv%d echo requests (pings) to the target, as `mtr` does, and %s of additional pings to make the routers along the path respond.",
				ipVersion, limitation),
			Settings:        settings,
			MeasuresHops:    true,
			IPVersion:       ipVersion,
			DefaultInterval: time.Second,
		},
		readTarget: func(settings Settings, host string) (*samplingTarget, error) {
			return readEchoTarget(ipVersion, settings, host)
		},
	}
}

func echoSettingDescriptions(ipVersion int) []SettingDescription {
	settings := []SettingDescription{
		{Name: "timeout", DefaultValue: "1.5", Unit: "seconds", Meaning: timeoutMeaning},
		{Name: "packetsize", selectsMeasurement: true, DefaultValue: "56", Unit: "bytes", Meaning: "Size of the data in the echo requests, without the IP and ICMP headers."},
		{Name: "tos", selectsMeasurement: true, DefaultValue: "0", Meaning: "Value of the type-of-service byte (IPv4) or the traffic-class byte (IPv6) in the packets, from 0 to 255."},
		{Name: "sourceaddress", selectsMeasurement: true, DefaultValue: "", Meaning: "IP address of this computer from which the probe sends the pings. If the setting is empty, the operating system selects the address."},
		{Name: "socket", DefaultValue: "automatic", Meaning: "Kind of the ICMP socket (automatic, unprivileged-datagram or raw). Raw sockets require administrator rights (root) or, on Linux, the capability CAP_NET_RAW."},
	}
	if ipVersion == 4 {
		settings = append(settings, ipVersionSettingDescription)
	}
	return settings
}

var ipVersionSettingDescription = SettingDescription{
	Name:         "ipversion",
	DefaultValue: "4",
	Meaning: "The probe uses only IPv4 with the value 4. With auto, it uses IPv6 for hosts without an IPv4 address, and for all hosts " +
		"while the computer can reach the internet only over IPv6. Deriba then translates IPv4 addresses with the NAT64 prefix of the " +
		"network, unless the computer has an IPv4 route to them.",
}

// readEchoTarget uses the default of maxhops for ICMP and ICMPv6. These types do not have the setting, but a
// sampling can also measure routes with them.
func readEchoTarget(ipVersion int, settings Settings, host string) (*samplingTarget, error) {
	timeout, err := settings.timeout(1.5, 60)
	if err != nil {
		return nil, err
	}
	echo, err := readEchoSettings(ipVersion, settings)
	if err != nil {
		return nil, err
	}
	target := &samplingTarget{
		lookupHost: host,
		timeout:    timeout,
		echo:       echo,
	}
	return target, nil
}

func readEchoSettings(ipVersion int, settings Settings) (*echoSettings, error) {
	maximumPayloadBytes := 65507 // 65535 minus the IPv4 and ICMP headers
	if ipVersion == 6 {
		maximumPayloadBytes = 65527 // 65535 minus the ICMPv6 header (the IPv6 header is not counted)
	}
	payloadBytes, err := settings.integer("packetsize", 56, 0, maximumPayloadBytes)
	if err != nil {
		return nil, err
	}
	typeOfService, err := settings.integer("tos", 0, 0, 255)
	if err != nil {
		return nil, err
	}
	sourceAddress := settings.text("sourceaddress", "")
	if sourceAddress != "" && net.ParseIP(sourceAddress) == nil {
		return nil, newSettingError("sourceaddress", "sourceaddress = %q is not valid. Write an IP address of this computer", sourceAddress)
	}
	socketKind, err := icmp.ParseSocketKind(settings.text("socket", "automatic"))
	if err != nil {
		return nil, newSettingError("socket", "%v", err)
	}
	// The pings to the target itself use the default time to live, so the probe cannot measure targets behind
	// more hops.
	maximumHops, err := settings.integer("maxhops", 30, 1, icmp.DefaultTimeToLive)
	if err != nil {
		return nil, err
	}
	followsNetwork, err := readFollowsNetwork(settings)
	if err != nil {
		return nil, err
	}
	echo := &echoSettings{
		ipVersion:      ipVersion,
		followsNetwork: followsNetwork,
		payloadBytes:   payloadBytes,
		typeOfService:  typeOfService,
		sourceAddress:  sourceAddress,
		socketKind:     socketKind,
		maximumHops:    maximumHops,
	}
	return echo, nil
}

// readFollowsNetwork returns true for ipversion = auto. Only the probe types for IPv4 have this setting. A
// source address determines the IP version, so auto cannot be combined with sourceaddress.
func readFollowsNetwork(settings Settings) (bool, error) {
	value, err := settings.choice("ipversion", "4", []string{"4", "auto"})
	if err != nil {
		return false, err
	}
	followsNetwork := value == "auto"
	if followsNetwork && settings.text("sourceaddress", "") != "" {
		return false, newSettingError("ipversion", "ipversion = auto cannot be combined with sourceaddress, because the source address determines the IP version. Remove one of the two settings")
	}
	return followsNetwork, nil
}
