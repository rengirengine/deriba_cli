package probe

// This file discovers the NAT64 prefix of a network (RFC 7050) and translates IPv4 addresses to IPv6
// addresses with this prefix (RFC 6052).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
)

// nat64DiscoveryName is the name for the discovery of the NAT64 prefix (RFC 7050). It has only the IPv4
// addresses 192.0.0.170 and 192.0.0.171. DNS64 servers respond to a query for its IPv6 addresses with these
// IPv4 addresses, embedded in the NAT64 prefix.
const nat64DiscoveryName = "ipv4only.arpa"

var nat64DiscoveryAddresses = [2]netip.Addr{
	netip.AddrFrom4([4]byte{192, 0, 0, 170}),
	netip.AddrFrom4([4]byte{192, 0, 0, 171}),
}

// wellKnownNAT64Prefix is the prefix that RFC 6052 reserves for all networks. It must not be used for IPv4
// addresses that are not global, such as private addresses.
var wellKnownNAT64Prefix = netip.MustParsePrefix("64:ff9b::/96")

var errWithoutNAT64 = errors.New("the network does not translate IPv4 addresses, because its DNS server does not return a NAT64 prefix for " + nat64DiscoveryName)

// discoverNAT64Prefix queries the DNS server of the network for the IPv6 addresses of ipv4only.arpa and
// extracts the NAT64 prefix (RFC 7050).
func discoverNAT64Prefix(ctx context.Context) (netip.Prefix, error) {
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip6", nat64DiscoveryName)
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) && dnsError.IsNotFound {
		return netip.Prefix{}, errWithoutNAT64
	}
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("cannot determine the NAT64 prefix of the network: %w", err)
	}
	prefix, found := nat64PrefixFromAddresses(addresses)
	if !found {
		return netip.Prefix{}, errWithoutNAT64
	}
	return prefix, nil
}

// nat64PrefixLengths contains the prefix lengths that RFC 6052 permits.
var nat64PrefixLengths = []int{96, 64, 56, 48, 40, 32}

// ipv4BytePositions returns the positions of the four IPv4 bytes in an IPv6 address with a NAT64 prefix of
// this length (RFC 6052, section 2.2). Prefixes shorter than 96 bits skip byte 8, which must be zero.
func ipv4BytePositions(prefixLength int) [4]int {
	switch prefixLength {
	case 32:
		return [4]int{4, 5, 6, 7}
	case 40:
		return [4]int{5, 6, 7, 9}
	case 48:
		return [4]int{6, 7, 9, 10}
	case 56:
		return [4]int{7, 9, 10, 11}
	case 64:
		return [4]int{9, 10, 11, 12}
	}
	return [4]int{12, 13, 14, 15}
}

// embedIPv4 returns the IPv6 address that consists of the NAT64 prefix and the IPv4 address (RFC 6052,
// section 2.2). The remaining bytes are zero.
func embedIPv4(prefix netip.Prefix, address netip.Addr) netip.Addr {
	prefixBytes := prefix.Masked().Addr().As16()
	var translated [16]byte
	copy(translated[:prefix.Bits()/8], prefixBytes[:prefix.Bits()/8])
	ipv4Bytes := address.As4()
	for index, position := range ipv4BytePositions(prefix.Bits()) {
		translated[position] = ipv4Bytes[index]
	}
	return netip.AddrFrom16(translated)
}

// nat64PrefixCandidate is a possible prefix. The fields foundAddress0 and foundAddress1 state which of the
// nat64DiscoveryAddresses were found after this prefix.
type nat64PrefixCandidate struct {
	prefix        netip.Prefix
	foundAddress0 bool
	foundAddress1 bool
}

// nat64PrefixFromAddresses returns the NAT64 prefix in the IPv6 addresses of ipv4only.arpa (RFC 7050, section
// 3). The second result is false if the prefix cannot be determined.
//
// For each permitted length, the function checks whether one of the nat64DiscoveryAddresses is at the
// positions of that length. Several lengths can match, because the prefix itself can contain the bytes of
// such an address. The DNS64 server returns one IPv6 address for each of the two IPv4 addresses, so the
// correct prefix is the one after which both were found. If the network has several NAT64 prefixes, the
// function returns the first one.
func nat64PrefixFromAddresses(addresses []netip.Addr) (netip.Prefix, bool) {
	var candidates []*nat64PrefixCandidate
	for _, address := range addresses {
		if !address.Is6() || address.Is4In6() {
			continue
		}
		for _, prefixLength := range nat64PrefixLengths {
			embeddedIndex, isEmbedded := embeddedDiscoveryAddress(address, prefixLength)
			if !isEmbedded {
				continue
			}
			prefix, err := address.Prefix(prefixLength)
			if err != nil {
				continue
			}
			candidate := findOrAddCandidate(&candidates, prefix)
			if embeddedIndex == 0 {
				candidate.foundAddress0 = true
			} else {
				candidate.foundAddress1 = true
			}
		}
	}
	var confirmed []netip.Prefix
	for _, candidate := range candidates {
		if candidate.foundAddress0 && candidate.foundAddress1 {
			confirmed = append(confirmed, candidate.prefix)
		}
	}
	switch {
	case len(confirmed) > 0:
		return confirmed[0], true
	case len(candidates) == 1:
		// Some servers return a single IPv6 address. The prefix is unambiguous if only one length matches.
		return candidates[0].prefix, true
	}
	return netip.Prefix{}, false
}

func findOrAddCandidate(candidates *[]*nat64PrefixCandidate, prefix netip.Prefix) *nat64PrefixCandidate {
	for _, candidate := range *candidates {
		if candidate.prefix == prefix {
			return candidate
		}
	}
	candidate := &nat64PrefixCandidate{prefix: prefix}
	*candidates = append(*candidates, candidate)
	return candidate
}

// embeddedDiscoveryAddress returns the index of the nat64DiscoveryAddresses entry that is embedded in the
// IPv6 address at the positions of the prefix length. The second result is false if neither address is
// embedded, or if byte 8 is not zero for a length that skips it.
func embeddedDiscoveryAddress(address netip.Addr, prefixLength int) (int, bool) {
	addressBytes := address.As16()
	if prefixLength < 96 && addressBytes[8] != 0 {
		return 0, false
	}
	var embedded [4]byte
	for index, position := range ipv4BytePositions(prefixLength) {
		embedded[index] = addressBytes[position]
	}
	embeddedAddress := netip.AddrFrom4(embedded)
	for index, discoveryAddress := range nat64DiscoveryAddresses {
		if embeddedAddress == discoveryAddress {
			return index, true
		}
	}
	return 0, false
}

// isTranslatable returns true if a NAT64 gateway with the prefix can reach the IPv4 address. Loopback,
// link-local, multicast and unspecified addresses never leave the network. The well-known prefix 64:ff9b::/96
// must not be used for other addresses that are not global, such as private addresses (RFC 6052, section
// 3.1).
func isTranslatable(address netip.Addr, prefix netip.Prefix) bool {
	if address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsMulticast() || address.IsUnspecified() {
		return false
	}
	if prefix.Masked() != wellKnownNAT64Prefix {
		return true
	}
	sharedAddressSpace := netip.MustParsePrefix("100.64.0.0/10")
	return !address.IsPrivate() && !sharedAddressSpace.Contains(address)
}
