package probe

import (
	"encoding/binary"
	"net"
	"testing"
)

type netlinkByteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

type netlinkTestRoute struct {
	family            byte
	destinationLength byte
	sourceLength      byte
	table             byte
	routeType         byte
	flags             uint32
	attributes        [][]byte
}

// netlinkAttribute encodes a struct rtattr and its value.
func netlinkAttribute(byteOrder netlinkByteOrder, attributeType uint16, value []byte) []byte {
	attribute := byteOrder.AppendUint16(nil, uint16(routeAttributeHeaderBytes+len(value)))
	attribute = byteOrder.AppendUint16(attribute, attributeType)
	attribute = append(attribute, value...)
	return append(attribute, make([]byte, netlinkAligned(len(attribute))-len(attribute))...)
}

func netlinkNumber(byteOrder netlinkByteOrder, value uint32) []byte {
	return byteOrder.AppendUint32(nil, value)
}

// netlinkDefaultRoute returns an IPv6 default route of the main table, with the attributes in the order of
// the kernel.
func netlinkDefaultRoute(byteOrder netlinkByteOrder, gateway string, interfaceIndex uint32, metric uint32) netlinkTestRoute {
	return netlinkTestRoute{
		family:    linuxAddressFamilyIPv6,
		table:     routeTableMain,
		routeType: routeTypeUnicast,
		attributes: [][]byte{
			netlinkAttribute(byteOrder, routeAttributeTable, netlinkNumber(byteOrder, routeTableMain)),
			netlinkAttribute(byteOrder, routeAttributePriority, netlinkNumber(byteOrder, metric)),
			netlinkAttribute(byteOrder, routeAttributeGateway, net.ParseIP(gateway).To16()),
			netlinkAttribute(byteOrder, routeAttributeInterface, netlinkNumber(byteOrder, interfaceIndex)),
		},
	}
}

func (testRoute netlinkTestRoute) inTable(byteOrder netlinkByteOrder, table uint32) netlinkTestRoute {
	moved := testRoute
	moved.table = byte(table)
	if table > 255 {
		moved.table = 252 // RT_TABLE_COMPAT
	}
	moved.attributes = append([][]byte{netlinkAttribute(byteOrder, routeAttributeTable, netlinkNumber(byteOrder, table))},
		testRoute.attributes[1:]...)
	return moved
}

// message encodes the route as an RTM_NEWROUTE message.
func (testRoute netlinkTestRoute) message(byteOrder netlinkByteOrder) []byte {
	// The protocol is RTPROT_RA, and the scope is RT_SCOPE_UNIVERSE.
	body := []byte{testRoute.family, testRoute.destinationLength, testRoute.sourceLength, 0,
		testRoute.table, 9, 0, testRoute.routeType}
	body = byteOrder.AppendUint32(body, testRoute.flags)
	for _, attribute := range testRoute.attributes {
		body = append(body, attribute...)
	}
	return netlinkMessage(byteOrder, netlinkNewRoute, body)
}

// netlinkMessage encodes a netlink message. The header contains the length, the type, the flags, the sequence
// number and the port.
func netlinkMessage(byteOrder netlinkByteOrder, messageType uint16, body []byte) []byte {
	message := byteOrder.AppendUint32(nil, uint32(netlinkHeaderBytes+len(body)))
	message = byteOrder.AppendUint16(message, messageType)
	message = append(message, make([]byte, netlinkHeaderBytes-6)...)
	message = append(message, body...)
	return append(message, make([]byte, netlinkAligned(len(message))-len(message))...)
}

// netlinkDump returns the messages of a dump, which ends with NLMSG_DONE.
func netlinkDump(byteOrder netlinkByteOrder, routes ...netlinkTestRoute) []byte {
	var dump []byte
	for _, testRoute := range routes {
		dump = append(dump, testRoute.message(byteOrder)...)
	}
	const netlinkDone = 3
	return append(dump, netlinkMessage(byteOrder, netlinkDone, make([]byte, 4))...)
}

// netlinkNexthop encodes a struct rtnexthop with a gateway attribute.
func netlinkNexthop(byteOrder netlinkByteOrder, flags byte, interfaceIndex uint32, gateway string) []byte {
	attribute := netlinkAttribute(byteOrder, routeAttributeGateway, net.ParseIP(gateway).To16())
	nexthop := byteOrder.AppendUint16(nil, uint16(nexthopHeaderBytes+len(attribute)))
	nexthop = append(nexthop, flags, 0)
	nexthop = byteOrder.AppendUint32(nexthop, interfaceIndex)
	return append(nexthop, attribute...)
}

var netlinkByteOrders = map[string]netlinkByteOrder{"little-endian": binary.LittleEndian, "big-endian": binary.BigEndian}

// The excluded routes have lower metrics than the gateway, but they are not default routes of the main table
// with a gateway address.
func TestGatewayFromTheIPv6RoutesOfLinux(t *testing.T) {
	for name, byteOrder := range netlinkByteOrders {
		excluded := map[string]netlinkTestRoute{}
		excluded["policy routing"] = netlinkDefaultRoute(byteOrder, "fe80::64", 4, 1).inTable(byteOrder, 100)
		excluded["a VRF"] = netlinkDefaultRoute(byteOrder, "fe80::65", 5, 1).inTable(byteOrder, 1000)
		tunnel := netlinkDefaultRoute(byteOrder, "fe80::66", 6, 1)
		tunnel.attributes = [][]byte{tunnel.attributes[0], tunnel.attributes[1], tunnel.attributes[3]}
		excluded["a tunnel without a gateway"] = tunnel
		network := netlinkDefaultRoute(byteOrder, "fe80::67", 3, 1)
		network.destinationLength = 64
		excluded["a network"] = network
		sourceSpecific := netlinkDefaultRoute(byteOrder, "fe80::68", 3, 1)
		sourceSpecific.sourceLength = 56
		excluded["a source prefix"] = sourceSpecific
		unreachable := netlinkDefaultRoute(byteOrder, "fe80::69", 3, 1)
		unreachable.routeType = 7 // RTN_UNREACHABLE
		excluded["an unreachable route"] = unreachable
		dead := netlinkDefaultRoute(byteOrder, "fe80::6a", 3, 1)
		dead.flags = nexthopFlagDead
		excluded["a dead route"] = dead
		ipv4 := netlinkDefaultRoute(byteOrder, "fe80::6b", 3, 1)
		ipv4.family = 2 // AF_INET
		excluded["an IPv4 route"] = ipv4
		unspecified := netlinkDefaultRoute(byteOrder, "::", 3, 1)
		excluded["the gateway ::"] = unspecified

		wiFi := netlinkDefaultRoute(byteOrder, "fe80::1", 3, 600)
		ethernet := netlinkDefaultRoute(byteOrder, "fe80::2", 2, 100)
		global := netlinkDefaultRoute(byteOrder, "2001:db8::1", 2, 1024)
		for excludedName, excludedRoute := range excluded {
			alone := netlinkDump(byteOrder, excludedRoute)
			if gateway, _ := gatewayFromNetlinkRoutes(alone, byteOrder); gateway != nil {
				t.Fatalf("%s, %s: got %v, want no gateway", name, excludedName, gateway)
			}
			dump := netlinkDump(byteOrder, excludedRoute, wiFi, ethernet, global)
			gateway, interfaceIndex := gatewayFromNetlinkRoutes(dump, byteOrder)
			if !gateway.Equal(net.ParseIP("fe80::2")) || interfaceIndex != 2 {
				t.Fatalf("%s, %s: got %v on interface %d, want fe80::2 on interface 2", name, excludedName, gateway, interfaceIndex)
			}
		}
		// The kernel prefers the first route if the metrics are equal.
		first, second := netlinkDefaultRoute(byteOrder, "fe80::a", 3, 1024), netlinkDefaultRoute(byteOrder, "fe80::b", 2, 1024)
		if gateway, _ := gatewayFromNetlinkRoutes(netlinkDump(byteOrder, first, second), byteOrder); !gateway.Equal(net.ParseIP("fe80::a")) {
			t.Fatalf("%s: got %v, want fe80::a, the first route with the lowest metric", name, gateway)
		}
	}
}

func TestGatewayFromAMultipathRouteOfLinux(t *testing.T) {
	for name, byteOrder := range netlinkByteOrders {
		nexthops := append(netlinkNexthop(byteOrder, nexthopFlagDead, 7, "fe80::7"), netlinkNexthop(byteOrder, 0, 8, "fe80::8")...)
		multipath := netlinkTestRoute{
			family:    linuxAddressFamilyIPv6,
			table:     routeTableMain,
			routeType: routeTypeUnicast,
			attributes: [][]byte{
				netlinkAttribute(byteOrder, routeAttributeTable, netlinkNumber(byteOrder, routeTableMain)),
				netlinkAttribute(byteOrder, routeAttributePriority, netlinkNumber(byteOrder, 1024)),
				netlinkAttribute(byteOrder, routeAttributeMultipath, nexthops),
			},
		}
		gateway, interfaceIndex := gatewayFromNetlinkRoutes(netlinkDump(byteOrder, multipath), byteOrder)
		if !gateway.Equal(net.ParseIP("fe80::8")) || interfaceIndex != 8 {
			t.Fatalf("%s: got %v on interface %d, want fe80::8 on interface 8", name, gateway, interfaceIndex)
		}
		allDead := multipath
		allDead.attributes = append(allDead.attributes[:2:2],
			netlinkAttribute(byteOrder, routeAttributeMultipath, netlinkNexthop(byteOrder, nexthopFlagDead, 7, "fe80::7")))
		if gateway, _ := gatewayFromNetlinkRoutes(netlinkDump(byteOrder, allDead), byteOrder); gateway != nil {
			t.Fatalf("%s: got %v from a route whose next hops are dead", name, gateway)
		}
	}
}

func TestGatewayFromMalformedRoutesOfLinux(t *testing.T) {
	byteOrder := binary.LittleEndian
	message := netlinkDefaultRoute(byteOrder, "fe80::1", 3, 600).message(byteOrder)
	for length := range message {
		if gateway, _ := gatewayFromNetlinkRoutes(message[:length], byteOrder); gateway != nil {
			t.Fatalf("the first %d of %d bytes yielded %v", length, len(message), gateway)
		}
	}
	shortGateway := netlinkDefaultRoute(byteOrder, "fe80::1", 3, 600)
	shortGateway.attributes[2] = netlinkAttribute(byteOrder, routeAttributeGateway, []byte{0xfe, 0x80})
	brokenAttribute := netlinkDefaultRoute(byteOrder, "fe80::1", 3, 600)
	brokenAttribute.attributes[0] = []byte{2, 0, 15, 0}
	for name, testRoute := range map[string]netlinkTestRoute{"a short gateway": shortGateway, "an attribute of length 2": brokenAttribute} {
		if gateway, _ := gatewayFromNetlinkRoutes(netlinkDump(byteOrder, testRoute), byteOrder); gateway != nil {
			t.Fatalf("%s: got %v, want no gateway", name, gateway)
		}
	}
}

func FuzzGatewayFromNetlinkRoutes(f *testing.F) {
	byteOrder := binary.LittleEndian
	f.Add(netlinkDump(byteOrder, netlinkDefaultRoute(byteOrder, "fe80::1", 3, 600)))
	f.Add(netlinkDump(byteOrder, netlinkTestRoute{
		family:    linuxAddressFamilyIPv6,
		table:     routeTableMain,
		routeType: routeTypeUnicast,
		attributes: [][]byte{netlinkAttribute(byteOrder, routeAttributeMultipath,
			append(netlinkNexthop(byteOrder, 0, 7, "fe80::7"), netlinkNexthop(byteOrder, 0, 8, "fe80::8")...))},
	}))
	f.Fuzz(func(t *testing.T, dump []byte) {
		gateway, _ := gatewayFromNetlinkRoutes(dump, byteOrder)
		if gateway != nil && len(gateway) != net.IPv6len {
			t.Fatalf("the gateway % x is not an IPv6 address", []byte(gateway))
		}
	})
}
