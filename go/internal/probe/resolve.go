package probe

// Host names are resolved before the timing starts, so the round-trip times do not include the name lookup.
// Curl is the exception, because curl also includes the lookup (see fetchURL).

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

// hostResolutionTimeout limits one call of lookupHostAddresses.
const hostResolutionTimeout = 5 * time.Second

// addressLookupFunction has the signature of lookupHostAddresses.
type addressLookupFunction func(ctx context.Context, host string) ([]net.IPAddr, error)

// resolveHost returns the address of host for one IP version. If host is an IP address of that version, it is
// returned unchanged, including the zone of an IPv6 address such as fe80::1%en0. For a host name, the result
// is the first address of that version from lookupAddresses. The address of GatewayHost is read from the
// routing table.
func resolveHost(ctx context.Context, host string, ipVersion int, lookupAddresses addressLookupFunction) (net.IPAddr, error) {
	addressText, zone, _ := strings.Cut(host, "%")
	literalAddress := net.ParseIP(addressText)
	if literalAddress != nil {
		isIPv4 := literalAddress.To4() != nil
		if isIPv4 != (ipVersion == 4) {
			return net.IPAddr{}, fmt.Errorf("%s is not an IPv%d address, which this probe requires", host, ipVersion)
		}
		if isIPv4 && zone != "" {
			return net.IPAddr{}, fmt.Errorf("the IPv4 address %s has a zone after the percent sign, which only IPv6 addresses can have", host)
		}
		return net.IPAddr{IP: literalAddress, Zone: zone}, nil
	}
	if host == GatewayHost {
		return DefaultGateway(ipVersion)
	}
	addresses, err := lookupAddresses(ctx, host)
	if err != nil {
		return net.IPAddr{}, fmt.Errorf("cannot find the IP address of %q: %w", host, err)
	}
	address, isFound := firstAddressOfVersion(addresses, ipVersion)
	if isFound {
		return address, nil
	}
	otherIPVersion := 4
	if ipVersion == 4 {
		otherIPVersion = 6
	}
	if len(addresses) == 1 {
		return net.IPAddr{}, fmt.Errorf("%q does not have an IPv%d address, but only an IPv%d address", host, ipVersion, otherIPVersion)
	}
	return net.IPAddr{}, fmt.Errorf("%q does not have an IPv%d address, but only %d IPv%d addresses", host, ipVersion, len(addresses), otherIPVersion)
}

func lookupHostAddresses(ctx context.Context, host string) ([]net.IPAddr, error) {
	lookupContext, cancel := context.WithTimeout(ctx, hostResolutionTimeout)
	defer cancel()
	return net.DefaultResolver.LookupIPAddr(lookupContext, host)
}

func firstAddressOfVersion(addresses []net.IPAddr, ipVersion int) (net.IPAddr, bool) {
	for _, address := range addresses {
		isIPv4 := address.IP.To4() != nil
		if isIPv4 == (ipVersion == 4) {
			return address, true
		}
	}
	return net.IPAddr{}, false
}

// lookupEitherVersion returns the IPv4 address of host, or its IPv6 address if it does not have an IPv4
// address. If both lookups fail, the error is that of the IPv4 lookup.
//
// On an IPv6-only network, the function prefers IPv6 unless the computer has a separate route to the IPv4
// address. Examples are 127.0.0.1 for localhost and a printer in the local network, whose service may listen
// only on that address. The IPv6 address comes from the DNS64 server of the network or from the translation
// of an IPv4 address with the NAT64 prefix. If neither is available, the IPv4 address is used through the
// CLAT of macOS. Without the CLAT, the error is that of the IPv6 lookup. It explains, for example, why the
// network cannot translate an IPv4 address.
func (network *networkFacts) lookupEitherVersion(ctx context.Context, host string) (net.IPAddr, error) {
	if !network.hasIPv6Alone() {
		address, err := network.resolveHost(ctx, host, 4)
		if err == nil {
			return address, nil
		}
		otherAddress, otherError := network.resolveHost(ctx, host, 6)
		if otherError == nil {
			return otherAddress, nil
		}
		return net.IPAddr{}, err
	}
	ipv4Address, ipv4Error := network.resolveHost(ctx, host, 4)
	ipv4Route := routeMissing
	if ipv4Error == nil {
		ipv4Route = network.routeTo(netipAddress(ipv4Address))
	}
	if ipv4Route == routeOwn {
		return ipv4Address, nil
	}
	ipv6Address, ipv6Error := network.resolveHost(ctx, host, 6)
	if ipv6Error == nil {
		return ipv6Address, nil
	}
	if ipv4Route == routeThroughCLAT {
		network.recordCLATUse()
		return ipv4Address, nil
	}
	return net.IPAddr{}, ipv6Error
}

// netipAddress converts the address and removes the IPv6 mapping of IPv4 addresses.
func netipAddress(address net.IPAddr) netip.Addr {
	converted, _ := netip.AddrFromSlice(address.IP)
	return converted.Unmap().WithZone(address.Zone)
}
