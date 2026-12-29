package sampler

import "strings"

// Network describes the path of the computer to the internet for each IP version. Equal paths have equal
// descriptions. A description is empty if the computer cannot reach the internet over this version.
type Network struct {
	IPv4 string `json:"ipv4"`
	IPv6 string `json:"ipv6"`
}

func (network Network) IsConnected() bool {
	return network != Network{}
}

// IsSameAs returns true if at least one IP version uses the same path in both descriptions. The other version
// can disappear temporarily while the computer remains in its network. For example, some routers withdraw
// IPv6 while the connection to the provider is down.
func (network Network) IsSameAs(other Network) bool {
	if network == other {
		return true
	}
	hasSameIPv4 := network.IPv4 != "" && network.IPv4 == other.IPv4
	hasSameIPv6 := network.IPv6 != "" && network.IPv6 == other.IPv6
	return hasSameIPv4 || hasSameIPv6
}

// DescriptionWithoutRoute describes a computer without a route to the internet.
const DescriptionWithoutRoute = "without a route to the internet"

func (network Network) String() string {
	if !network.IsConnected() {
		return DescriptionWithoutRoute
	}
	var ways []string
	for _, way := range []string{network.IPv4, network.IPv6} {
		if way != "" {
			ways = append(ways, way)
		}
	}
	return strings.Join(ways, "; ")
}
