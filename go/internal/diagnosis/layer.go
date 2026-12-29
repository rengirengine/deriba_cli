package diagnosis

import (
	"net/netip"
	"slices"
	"strings"
)

// Layer is the part of the network in which a target is located.
type Layer string

const (
	// LayerRouter is the default gateway of the computer.
	LayerRouter Layer = "router"
	// LayerLocalNetwork contains the other devices in the local network.
	LayerLocalNetwork Layer = "local_network"
	// LayerInternet contains the targets behind the router.
	LayerInternet Layer = "internet"
	// LayerThisComputer contains the targets on the computer itself. The diagnosis ignores them, because they do
	// not depend on the network.
	LayerThisComputer Layer = "this_computer"
)

// gatewayHost is the host that represents the default gateway in the configuration. It must equal
// probe.GatewayHost.
const gatewayHost = "_gateway"

// localDomains are the domain of multicast DNS, the domain that RFC 8375 reserves for home networks, and the
// domains that routers commonly assign to their networks.
var localDomains = []string{".local", ".lan", ".home", ".home.arpa", ".internal", ".localdomain"}

// routerNames are the host names of common home routers. Names below them, such as nas.fritz.box, belong to
// devices in the network of the router. The list contains complete names, because an ending such as .box is a
// public domain.
var routerNames = []string{
	"fritz.box",
	"speedport.ip",
	"easy.box",
	"kabel.box",
	"homerouter.cpe",
	"router.asus.com",
	"www.asusrouter.com",
	"tplinkwifi.net",
	"routerlogin.net",
	"mafreebox.freebox.fr",
}

// LayerOf returns the layer of a target. gatewayAddresses are the gateways of the network at the time of the
// pings. The host name decides only if the address is unknown, because the same name can belong to a router
// in one network and to a public server in another.
func LayerOf(host string, pingedAddress string, gatewayAddresses []string) Layer {
	address, isKnown := addressOfHost(pingedAddress)
	if !isKnown {
		address, isKnown = addressOfHost(host)
	}
	isGateway := slices.ContainsFunc(gatewayAddresses, func(text string) bool {
		gatewayAddress, isAddress := addressOfHost(text)
		return isAddress && gatewayAddress == address
	})
	switch {
	case host == gatewayHost || isGateway:
		return LayerRouter
	case !isKnown:
		return layerOfName(host)
	case address.IsLoopback():
		return LayerThisComputer
	case address.IsPrivate(), address.IsLinkLocalUnicast():
		return LayerLocalNetwork
	}
	return LayerInternet
}

// layerOfName assigns a name to the local network if it does not contain a period, ends in a local domain or
// is below a router name.
func layerOfName(name string) Layer {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return LayerThisComputer
	}
	isBelowName := func(parent string) bool {
		return strings.HasSuffix(name, "."+parent)
	}
	isInLocalDomain := func(domain string) bool {
		return strings.HasSuffix(name, domain)
	}
	switch {
	case slices.Contains(routerNames, name):
		return LayerRouter
	case !strings.Contains(name, "."),
		slices.ContainsFunc(localDomains, isInLocalDomain),
		slices.ContainsFunc(routerNames, isBelowName):
		return LayerLocalNetwork
	}
	return LayerInternet
}

// addressOfHost parses a host that is written as an IP address and removes its zone. The second result is
// false for a name.
func addressOfHost(host string) (netip.Addr, bool) {
	addressText, _, _ := strings.Cut(strings.Trim(strings.TrimSpace(host), "[]"), "%")
	address, err := netip.ParseAddr(addressText)
	if err != nil {
		return netip.Addr{}, false
	}
	return address.Unmap(), true
}
