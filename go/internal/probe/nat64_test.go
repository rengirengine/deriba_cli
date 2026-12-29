package probe

import (
	"net/netip"
	"testing"
)

// The test cases are the examples of RFC 6052, section 2.4.
func TestEmbedIPv4FollowsRFC6052(t *testing.T) {
	address := netip.MustParseAddr("192.0.2.33")
	for prefix, want := range map[string]string{
		"2001:db8::/32":         "2001:db8:c000:221::",
		"2001:db8:100::/40":     "2001:db8:1c0:2:21::",
		"2001:db8:122::/48":     "2001:db8:122:c000:2:2100::",
		"2001:db8:122:300::/56": "2001:db8:122:3c0:0:221::",
		"2001:db8:122:344::/64": "2001:db8:122:344:c0:2:2100:0",
		"2001:db8:122:344::/96": "2001:db8:122:344::c000:221",
		"64:ff9b::/96":          "64:ff9b::c000:221",
	} {
		got := embedIPv4(netip.MustParsePrefix(prefix), address)
		if got != netip.MustParseAddr(want) {
			t.Fatalf("%s with %s: got %s, want %s", address, prefix, got, want)
		}
	}
}

func TestNAT64PrefixFromTheAddressesOfIPv4OnlyArpa(t *testing.T) {
	for _, prefixText := range []string{
		"2001:db8::/32", "2001:db8:100::/40", "2001:db8:122::/48",
		"2001:db8:122:300::/56", "2001:db8:122:344::/64", "64:ff9b::/96",
	} {
		prefix := netip.MustParsePrefix(prefixText)
		answers := []netip.Addr{
			embedIPv4(prefix, nat64DiscoveryAddresses[0]),
			embedIPv4(prefix, nat64DiscoveryAddresses[1]),
		}
		got, found := nat64PrefixFromAddresses(answers)
		if !found || got != prefix {
			t.Fatalf("answers %v: got %v (found %v), want %s", answers, got, found, prefix)
		}
		// Some servers return a single address.
		got, found = nat64PrefixFromAddresses(answers[1:])
		if !found || got != prefix {
			t.Fatalf("answer %v: got %v (found %v), want %s", answers[1], got, found, prefix)
		}
	}
	for name, answers := range map[string][]string{
		"no answers":                  nil,
		"an address without NAT64":    {"2001:db8::1"},
		"an IPv4 address":             {"192.0.0.170"},
		"an IPv4-mapped IPv6 address": {"::ffff:192.0.0.170"},
		"a non-zero byte 8":           {"2001:db8:c000:aa:ff00::"},
	} {
		var addresses []netip.Addr
		for _, answer := range answers {
			addresses = append(addresses, netip.MustParseAddr(answer))
		}
		if got, found := nat64PrefixFromAddresses(addresses); found {
			t.Fatalf("%s: got %v, want no prefix", name, got)
		}
	}
}

// A prefix of 96 bits contains the bytes of 192.0.0.170 at the positions for a prefix of 32 bits, so both
// lengths match. The second address of ipv4only.arpa resolves the ambiguity.
func TestNAT64PrefixWithTheBytesOfADiscoveryAddressInside(t *testing.T) {
	prefix := netip.MustParsePrefix("2001:db8:c000:aa::/96")
	answers := []netip.Addr{
		embedIPv4(prefix, nat64DiscoveryAddresses[0]),
		embedIPv4(prefix, nat64DiscoveryAddresses[1]),
	}
	got, found := nat64PrefixFromAddresses(answers)
	if !found || got != prefix {
		t.Fatalf("got %v (found %v), want %s", got, found, prefix)
	}
	if got, found := nat64PrefixFromAddresses(answers[:1]); found {
		t.Fatalf("one ambiguous answer: got %v, want no prefix", got)
	}
}

func TestNAT64PrefixOfANetworkWithTwoPrefixes(t *testing.T) {
	first := netip.MustParsePrefix("64:ff9b::/96")
	second := netip.MustParsePrefix("2001:db8:64::/96")
	answers := []netip.Addr{
		embedIPv4(first, nat64DiscoveryAddresses[0]),
		embedIPv4(first, nat64DiscoveryAddresses[1]),
		embedIPv4(second, nat64DiscoveryAddresses[0]),
		embedIPv4(second, nat64DiscoveryAddresses[1]),
	}
	if got, found := nat64PrefixFromAddresses(answers); !found || got != first {
		t.Fatalf("got %v (found %v), want the first prefix %s", got, found, first)
	}
}

func TestIsTranslatable(t *testing.T) {
	wellKnown := wellKnownNAT64Prefix
	networkSpecific := netip.MustParsePrefix("2001:db8:64::/96")
	for _, testCase := range []struct {
		address    string
		prefix     netip.Prefix
		translates bool
	}{
		{"1.1.1.1", wellKnown, true},
		{"1.1.1.1", networkSpecific, true},
		{"10.0.0.1", wellKnown, false},
		{"10.0.0.1", networkSpecific, true},
		{"192.168.1.1", wellKnown, false},
		{"100.64.0.1", wellKnown, false},
		{"100.64.0.1", networkSpecific, true},
		{"127.0.0.1", networkSpecific, false},
		{"169.254.1.1", networkSpecific, false},
		{"224.0.0.1", networkSpecific, false},
		{"0.0.0.0", networkSpecific, false},
	} {
		got := isTranslatable(netip.MustParseAddr(testCase.address), testCase.prefix)
		if got != testCase.translates {
			t.Fatalf("isTranslatable(%s, %s) = %v, want %v", testCase.address, testCase.prefix, got, testCase.translates)
		}
	}
}
