package probe

// Some networks provide only IPv6, for example those of many mobile providers and the NAT64 network with
// which Apple reviews apps. The NAT64 gateway of such a network translates IPv6 packets to IPv4. The IPv6
// address for an IPv4 host consists of the NAT64 prefix of the network and the IPv4 address. This file
// determines which IP versions have a route to the internet and translates IPv4 addresses on such networks
// (see nat64.go).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"sync"
)

// routeCheckAddresses are the addresses of a.root-servers.net. The computer can reach the internet over an IP
// version if the system has a route to the address of that version. No packets are sent to these addresses.
var routeCheckAddresses = map[int]netip.Addr{
	4: netip.AddrFrom4([4]byte{198, 41, 0, 4}),
	6: netip.MustParseAddr("2001:503:ba3e::2:30"),
}

// clatPrefix contains the IPv4 addresses of the CLAT of macOS (RFC 7335). On an IPv6-only network, macOS 13
// and later assign the computer an address from this prefix, such as 192.0.0.2, and an IPv4 default route
// through 192.0.0.1. The CLAT translates the IPv4 packets of this route to IPv6 for the NAT64 gateway of the
// network (464XLAT, RFC 6877). It cannot translate the addresses of the prefix itself, so packets to its
// gateway 192.0.0.1 never leave the computer.
var clatPrefix = netip.MustParsePrefix("192.0.0.0/29")

// routeKind is the kind of route that the system selects for an address.
type routeKind int

const (
	// routeMissing means that the address does not have a usable route.
	routeMissing routeKind = iota
	// routeOwn means that the address has a route without the CLAT.
	routeOwn
	// routeThroughCLAT means that the computer reaches the IPv4 address only through the CLAT of macOS (see
	// clatPrefix).
	routeThroughCLAT
)

// networkFacts stores properties of the current network. The first use determines which IP versions have a
// route to the internet, and the first translation of an IPv4 address discovers the NAT64 prefix. Neither is
// repeated. The computer can change networks, so a sampling creates new facts for each lookup and each check.
// Only the short measurements of Measure share them.
type networkFacts struct {
	// Tests replace these functions (see systemNetworkFacts).
	routeTo         func(address netip.Addr) routeKind
	findNAT64Prefix func(ctx context.Context) (netip.Prefix, error)
	lookupAddresses addressLookupFunction
	internetPath    func(ipVersion int) outgoingPath

	routesOnce   sync.Once
	hasIPv4Route bool
	hasIPv6Route bool
	// hasCLAT is true if IPv4 reaches the internet only through the CLAT of macOS, which means that the network
	// provides only IPv6.
	hasCLAT bool

	// prefixMutex is locked during the discovery of the prefix. prefix and prefixError do not change after
	// isPrefixKnown is true.
	prefixMutex   sync.Mutex
	isPrefixKnown bool
	prefix        netip.Prefix
	prefixError   error

	// mutex protects hasTranslated, hasUsedCLAT and names.
	mutex         sync.Mutex
	hasTranslated bool
	hasUsedCLAT   bool
	// names contains the results of lookupHostAddresses by host name.
	names map[string]nameLookup
}

type nameLookup struct {
	addresses []net.IPAddr
	err       error
}

// newNetworkFacts is a variable so that tests can replace it.
var newNetworkFacts = systemNetworkFacts

func systemNetworkFacts() *networkFacts {
	return &networkFacts{
		routeTo:         routeTo,
		findNAT64Prefix: discoverNAT64Prefix,
		lookupAddresses: lookupHostAddresses,
		internetPath:    systemInternetPath,
	}
}

// NetworkDescription describes the current network for `deriba doctor`.
type NetworkDescription struct {
	IPv4 IPVersionDescription
	IPv6 IPVersionDescription
	// NAT64Prefix and NAT64Error are set only on an IPv6-only network, because the probes do not need the prefix
	// on other networks. NAT64Error is the reason why the prefix is unknown.
	NAT64Prefix netip.Prefix
	NAT64Error  error
}

type IPVersionDescription struct {
	// ReachesInternet is true if the system has a route to the internet for this IP version.
	ReachesInternet bool
	// ThroughCLAT is true if IPv4 reaches the internet only through the CLAT of macOS (see clatPrefix).
	ThroughCLAT bool
	// Gateway is the default gateway, to which the host _gateway refers. Its IP is nil if the default routes do
	// not have a gateway address. GatewayError is the reason why the probes cannot measure a gateway, for
	// example because the routing table could not be read.
	Gateway      net.IPAddr
	GatewayError error
	// InterfaceName is the interface through which packets to the internet leave the computer, such as en0 or
	// utun4. It is empty if the IP version does not reach the internet or if the interface is unknown.
	InterfaceName string
	// IsPointToPoint is true if that interface is a point-to-point link, such as the tunnel of a VPN. Gateway is
	// still the router of the local network in this case (see DefaultGateway).
	IsPointToPoint bool
	// SourceAddress is the source address of packets to the internet, or the zero address if it is unknown.
	SourceAddress netip.Addr
}

// HasIPv6Alone returns true if the network provides only IPv6. IPv4 is then missing or available only through
// the CLAT of macOS.
func (description NetworkDescription) HasIPv6Alone() bool {
	return description.IPv6.ReachesInternet && (!description.IPv4.ReachesInternet || description.IPv4.ThroughCLAT)
}

// DescribeNetwork examines the current network. On an IPv6-only network, it also discovers the NAT64 prefix.
func DescribeNetwork(ctx context.Context) NetworkDescription {
	network := newNetworkFacts()
	description := network.describeRoutes()
	if description.HasIPv6Alone() {
		description.NAT64Prefix, description.NAT64Error = network.nat64Prefix(ctx)
	}
	return description
}

func (network *networkFacts) describeIPVersion(ipVersion int, reachesInternet bool) IPVersionDescription {
	description := IPVersionDescription{ReachesInternet: reachesInternet}
	gateway, err := routingTableGateway(ipVersion)
	switch {
	case errors.Is(err, ErrGatewayOfCLAT):
		description.GatewayError = err
	case err != nil:
		description.GatewayError = fmt.Errorf("cannot read the routing table: %w", err)
	default:
		description.Gateway = gateway
	}
	if reachesInternet {
		path := network.internetPath(ipVersion)
		description.InterfaceName = path.interfaceName
		description.IsPointToPoint = path.isPointToPoint
		description.SourceAddress = path.sourceAddress
	}
	return description
}

// routeTo returns the kind of route that the system selects for the address, including the rules of a VPN.
func routeTo(address netip.Addr) routeKind {
	source, hasRoute := sourceAddressTo(address)
	return classifyRoute(runtime.GOOS, address, source, hasRoute)
}

// sourceAddressTo returns the source address that the system selects for packets to the address. It connects
// a UDP socket, which selects a route without sending a packet. The second result is false if the system does
// not have a route.
func sourceAddressTo(address netip.Addr) (netip.Addr, bool) {
	networkName := "udp4"
	if address.Is6() {
		networkName = "udp6"
	}
	connection, err := net.DialUDP(networkName, nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(address, 53)))
	if err != nil {
		return netip.Addr{}, false
	}
	localAddress, _ := connection.LocalAddr().(*net.UDPAddr)
	_ = connection.Close()
	if localAddress == nil {
		return netip.Addr{}, true
	}
	return localAddress.AddrPort().Addr().Unmap(), true
}

// classifyRoute determines the kind of a route from the source address that the system selects for the
// destination.
//
// Routers do not forward packets with a link-local source address (RFC 3927, RFC 4291), so such a route is
// not usable for other destinations. Linux can have a default route of this kind. For example, dhcpcd and
// avahi-autoipd add one if DHCP does not respond on an IPv6-only network.
//
// On macOS, a source address in clatPrefix belongs to the CLAT. Linux uses the same prefix for DS-Lite, whose
// tunnel transports IPv4 itself. Therefore, the CLAT is detected only on macOS.
func classifyRoute(operatingSystem string, destination netip.Addr, source netip.Addr, hasRoute bool) routeKind {
	switch {
	case !hasRoute:
		return routeMissing
	case source.IsLinkLocalUnicast() && !destination.IsLinkLocalUnicast():
		return routeMissing
	case operatingSystem == "darwin" && clatPrefix.Contains(source):
		return routeThroughCLAT
	}
	return routeOwn
}

// findRoutes determines once which IP versions have a route to the internet. The CLAT of macOS does not count
// as an IPv4 route, because the network then provides only IPv6.
func (network *networkFacts) findRoutes() {
	network.routesOnce.Do(func() {
		ipv4Route := network.routeTo(routeCheckAddresses[4])
		network.hasIPv4Route = ipv4Route == routeOwn
		network.hasCLAT = ipv4Route == routeThroughCLAT
		network.hasIPv6Route = network.routeTo(routeCheckAddresses[6]) == routeOwn
	})
}

// hasIPv6Alone corresponds to NetworkDescription.HasIPv6Alone.
func (network *networkFacts) hasIPv6Alone() bool {
	network.findRoutes()
	return network.hasIPv6Route && !network.hasIPv4Route
}

func (network *networkFacts) recordCLATUse() {
	network.mutex.Lock()
	network.hasUsedCLAT = true
	network.mutex.Unlock()
}

// resolveHost returns the address of host for one IP version. If the caller requests an IPv6 address for an
// IPv4 address, the method translates the address (see translate). It does not translate host names, because
// the DNS64 server of a NAT64 network returns translated addresses for them.
func (network *networkFacts) resolveHost(ctx context.Context, host string, ipVersion int) (net.IPAddr, error) {
	literalAddress, err := netip.ParseAddr(host)
	if ipVersion == 6 && err == nil && literalAddress.Is4() {
		translated, isTranslated, err := network.translate(ctx, literalAddress, ipVersion)
		if err != nil {
			return net.IPAddr{}, untranslatableAddressError(host, err)
		}
		if isTranslated {
			return net.IPAddr{IP: net.IP(translated.AsSlice())}, nil
		}
	}
	return resolveHost(ctx, host, ipVersion, network.lookupHostAddresses)
}

// lookupHostAddresses returns the addresses of a host name and stores the result, including an error.
// lookupEitherVersion looks up a name first for IPv4 and then for IPv6, and must wait at most once for
// hostResolutionTimeout. The result of a canceled lookup is not stored.
func (network *networkFacts) lookupHostAddresses(ctx context.Context, host string) ([]net.IPAddr, error) {
	network.mutex.Lock()
	lookup, isKnown := network.names[host]
	network.mutex.Unlock()
	if isKnown {
		return lookup.addresses, lookup.err
	}
	addresses, err := network.lookupAddresses(ctx, host)
	if ctx.Err() != nil {
		return addresses, err
	}
	network.mutex.Lock()
	defer network.mutex.Unlock()
	if network.names == nil {
		network.names = map[string]nameLookup{}
	}
	network.names[host] = nameLookup{addresses: addresses, err: err}
	return addresses, err
}

// untranslatableAddressError wraps the error of translate for an IPv4 host that does not have an IPv4 route
// either.
func untranslatableAddressError(host string, err error) error {
	return fmt.Errorf("%s is an IPv4 address, but the computer can reach the internet only over IPv6: %w", host, err)
}

// translate returns the IPv6 address with which the NAT64 gateway of an IPv6-only network reaches an IPv4
// address. The second result is false if the address can be used unchanged.
//
// Addresses that have their own IPv4 route are not translated, for example a printer on a network with IPv4
// but without a default route. The NAT64 gateway would search for them in another network.
//
// If the translation fails, the address is also used unchanged when the CLAT of macOS reaches it and
// ipVersion is 0, which means that the caller accepts both versions. This occurs on networks that announce
// the NAT64 prefix only to the CLAT and do not have a DNS64 server from which discoverNAT64Prefix could learn
// it.
func (network *networkFacts) translate(ctx context.Context, address netip.Addr, ipVersion int) (netip.Addr, bool, error) {
	if !network.hasIPv6Alone() {
		return netip.Addr{}, false, nil
	}
	route := network.routeTo(address)
	if route == routeOwn {
		return netip.Addr{}, false, nil
	}
	prefix, err := network.nat64Prefix(ctx)
	if err == nil && !isTranslatable(address, prefix) {
		err = fmt.Errorf("the network cannot translate this address with its NAT64 prefix %s", prefix)
	}
	if err != nil && route == routeThroughCLAT && ipVersion == 0 {
		network.recordCLATUse()
		return netip.Addr{}, false, nil
	}
	if err != nil {
		return netip.Addr{}, false, err
	}
	network.mutex.Lock()
	network.hasTranslated = true
	network.mutex.Unlock()
	return embedIPv4(prefix, address), true, nil
}

// nat64Prefix discovers the NAT64 prefix on the first call and returns the same prefix or error on later
// calls. The result of a canceled discovery is not stored.
func (network *networkFacts) nat64Prefix(ctx context.Context) (netip.Prefix, error) {
	network.prefixMutex.Lock()
	defer network.prefixMutex.Unlock()
	if network.isPrefixKnown {
		return network.prefix, network.prefixError
	}
	lookupContext, cancel := context.WithTimeout(ctx, hostResolutionTimeout)
	defer cancel()
	prefix, err := network.findNAT64Prefix(lookupContext)
	if ctx.Err() != nil {
		return prefix, err
	}
	network.prefix = prefix
	network.prefixError = err
	network.isPrefixKnown = true
	return prefix, err
}

// notes returns the notes of a measurement about translated IPv4 addresses and the use of the CLAT.
func (network *networkFacts) notes() []string {
	network.mutex.Lock()
	defer network.mutex.Unlock()
	var notes []string
	if network.hasTranslated {
		notes = append(notes, fmt.Sprintf("Deriba translated IPv4 addresses to IPv6 with the NAT64 prefix %s of the network, because the computer can reach the internet only over IPv6.",
			network.prefix))
	}
	if network.hasUsedCLAT {
		notes = append(notes, "Pings to IPv4 addresses passed through the CLAT of macOS, which translates IPv4 to IPv6, because the network did not provide IPv6 addresses for these hosts.")
	}
	return notes
}
