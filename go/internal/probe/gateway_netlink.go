package probe

// Linux also lists its IPv6 routes in /proc/net/ipv6_route. However, that file contains the routes of all
// routing tables without naming the table. This file does not have a build tag, so that its tests run on
// every operating system.

import (
	"encoding/binary"
	"net"
)

// The values are from linux/netlink.h and linux/rtnetlink.h. The syscall package defines them only on Linux.
const (
	netlinkHeaderBytes        = 16 // struct nlmsghdr
	netlinkAlignmentBytes     = 4  // NLMSG_ALIGNTO and RTA_ALIGNTO
	netlinkAttributeTypeMask  = 0x3fff
	netlinkNewRoute           = 24  // RTM_NEWROUTE
	routeHeaderBytes          = 12  // struct rtmsg
	routeAttributeHeaderBytes = 4   // struct rtattr
	nexthopHeaderBytes        = 8   // struct rtnexthop
	linuxAddressFamilyIPv6    = 10  // AF_INET6
	routeTypeUnicast          = 1   // RTN_UNICAST
	routeTableMain            = 254 // RT_TABLE_MAIN
	nexthopFlagDead           = 1   // RTNH_F_DEAD
	routeAttributeInterface   = 4   // RTA_OIF
	routeAttributeGateway     = 5   // RTA_GATEWAY
	routeAttributePriority    = 6   // RTA_PRIORITY
	routeAttributeMultipath   = 9   // RTA_MULTIPATH
	routeAttributeTable       = 15  // RTA_TABLE
)

type netlinkGateway struct {
	address        net.IP
	interfaceIndex int
	metric         uint32
}

// gatewayFromNetlinkRoutes returns the gateway of the IPv6 default route with the lowest metric in the main
// routing table, and the index of its interface. The address is nil if there is no such route. The kernel
// uses the main table for programs that do not select another table. The other tables, for example those of
// VRFs and policy routing, are ignored.
//
// messages is the result of an RTM_GETROUTE dump, and byteOrder is the byte order of the computer.
func gatewayFromNetlinkRoutes(messages []byte, byteOrder binary.ByteOrder) (net.IP, int) {
	var selected *netlinkGateway
	for len(messages) >= netlinkHeaderBytes {
		length := int(byteOrder.Uint32(messages))
		if length < netlinkHeaderBytes || length > len(messages) {
			break
		}
		if byteOrder.Uint16(messages[4:]) == netlinkNewRoute {
			candidate, isDefaultRoute := ipv6DefaultRoute(messages[netlinkHeaderBytes:length], byteOrder)
			if isDefaultRoute && (selected == nil || candidate.metric < selected.metric) {
				selected = &candidate
			}
		}
		messages = messages[min(netlinkAligned(length), len(messages)):]
	}
	if selected == nil {
		return nil, 0
	}
	return selected.address, selected.interfaceIndex
}

// ipv6DefaultRoute decodes the body of an RTM_NEWROUTE message. It returns false unless the message contains
// an IPv6 default route of the main table with a gateway address.
func ipv6DefaultRoute(body []byte, byteOrder binary.ByteOrder) (netlinkGateway, bool) {
	if len(body) < routeHeaderBytes {
		return netlinkGateway{}, false
	}
	// The fields of struct rtmsg are the family, the lengths of the destination and source prefixes, the type of
	// service, the table, the protocol, the scope, the type and the flags, in this order.
	family, destinationLength, sourceLength, routeType := body[0], body[1], body[2], body[7]
	flags := byteOrder.Uint32(body[8:])
	isDefaultRoute := family == linuxAddressFamilyIPv6 && destinationLength == 0 && sourceLength == 0 &&
		routeType == routeTypeUnicast && flags&nexthopFlagDead == 0
	if !isDefaultRoute {
		return netlinkGateway{}, false
	}
	// Table numbers above 255 are only in RTA_TABLE.
	table := uint32(body[4])
	var gateway netlinkGateway
	forEachNetlinkAttribute(body[routeHeaderBytes:], byteOrder, func(attributeType uint16, value []byte) {
		switch {
		case attributeType == routeAttributeTable && len(value) >= 4:
			table = byteOrder.Uint32(value)
		case attributeType == routeAttributeGateway && len(value) == net.IPv6len:
			gateway.address = net.IP(append([]byte{}, value...))
		case attributeType == routeAttributeInterface && len(value) >= 4:
			gateway.interfaceIndex = int(byteOrder.Uint32(value))
		case attributeType == routeAttributePriority && len(value) >= 4:
			gateway.metric = byteOrder.Uint32(value)
		case attributeType == routeAttributeMultipath && gateway.address == nil:
			gateway.address, gateway.interfaceIndex = firstLiveNexthop(value, byteOrder)
		}
	})
	if table != routeTableMain || gateway.address == nil || gateway.address.IsUnspecified() {
		return netlinkGateway{}, false
	}
	return gateway, true
}

// firstLiveNexthop returns the gateway and the interface index of the first next hop that is not dead, or
// nil. The value of RTA_MULTIPATH is a list of struct rtnexthop, each followed by its attributes.
func firstLiveNexthop(nexthops []byte, byteOrder binary.ByteOrder) (net.IP, int) {
	for len(nexthops) >= nexthopHeaderBytes {
		length := int(byteOrder.Uint16(nexthops))
		if length < nexthopHeaderBytes || length > len(nexthops) {
			break
		}
		// The fields of struct rtnexthop are the length, the flags, the number of hops and the interface index, in
		// this order.
		flags := nexthops[2]
		interfaceIndex := int(int32(byteOrder.Uint32(nexthops[4:])))
		var address net.IP
		forEachNetlinkAttribute(nexthops[nexthopHeaderBytes:length], byteOrder, func(attributeType uint16, value []byte) {
			if attributeType == routeAttributeGateway && len(value) == net.IPv6len {
				address = net.IP(append([]byte{}, value...))
			}
		})
		if flags&nexthopFlagDead == 0 && address != nil && !address.IsUnspecified() {
			return address, interfaceIndex
		}
		nexthops = nexthops[min(netlinkAligned(length), len(nexthops)):]
	}
	return nil, 0
}

// forEachNetlinkAttribute calls visit for each attribute in a list of struct rtattr. It stops at the first
// attribute with an invalid length.
func forEachNetlinkAttribute(attributes []byte, byteOrder binary.ByteOrder, visit func(attributeType uint16, value []byte)) {
	for len(attributes) >= routeAttributeHeaderBytes {
		length := int(byteOrder.Uint16(attributes))
		if length < routeAttributeHeaderBytes || length > len(attributes) {
			return
		}
		visit(byteOrder.Uint16(attributes[2:])&netlinkAttributeTypeMask, attributes[routeAttributeHeaderBytes:length])
		attributes = attributes[min(netlinkAligned(length), len(attributes)):]
	}
}

// netlinkAligned extends length to a multiple of netlinkAlignmentBytes, because netlink messages and
// attributes are padded.
func netlinkAligned(length int) int {
	return (length + netlinkAlignmentBytes - 1) &^ (netlinkAlignmentBytes - 1)
}
