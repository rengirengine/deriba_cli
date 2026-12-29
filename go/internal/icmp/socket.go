package icmp

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"runtime"
	"syscall"
	"time"
)

type SocketKind int

const (
	// SocketKindAutomatic opens an unprivileged datagram socket, or a raw socket if the system does not permit
	// or support datagram sockets.
	SocketKindAutomatic SocketKind = iota
	// SocketKindUnprivilegedDatagram is available to all users on macOS. On Linux, net.ipv4.ping_group_range
	// must include a group of the user.
	SocketKindUnprivilegedDatagram
	// SocketKindRaw requires root or CAP_NET_RAW.
	SocketKindRaw
)

func (kind SocketKind) String() string {
	switch kind {
	case SocketKindAutomatic:
		return "automatic"
	case SocketKindUnprivilegedDatagram:
		return "unprivileged-datagram"
	case SocketKindRaw:
		return "raw"
	}
	return fmt.Sprintf("SocketKind(%d)", int(kind))
}

func ParseSocketKind(name string) (SocketKind, error) {
	socketKinds := []SocketKind{SocketKindAutomatic, SocketKindUnprivilegedDatagram, SocketKindRaw}
	for _, kind := range socketKinds {
		if kind.String() == name {
			return kind, nil
		}
	}
	return 0, fmt.Errorf("socket = %q is not valid. Write automatic, unprivileged-datagram or raw", name)
}

type ListenOptions struct {
	// IPVersion is 4 or 6.
	IPVersion  int
	SocketKind SocketKind
	// SourceAddress is the local address to send from. If it is empty, the system chooses the address.
	SourceAddress string
	// TypeOfService is the IPv4 type-of-service byte or the IPv6 traffic class. 0 keeps the default of the
	// system.
	TypeOfService int
	// NeedsRouterReplies is true if ReceiveReply must return the "time exceeded" messages of routers. Listen
	// then opens a raw socket on Linux, whose datagram sockets do not deliver these messages.
	NeedsRouterReplies bool
	// Interface is the interface that sends the packets. If it is nil, the routing table determines the
	// interface.
	Interface *net.Interface
}

// Socket is an open ICMP echo socket. Several goroutines can send at the same time, but only one can receive.
type Socket struct {
	connection     net.PacketConn
	kind           SocketKind
	ipVersion      int
	echoIdentifier uint16
	// OpenSender opens its sockets with the same source and typeOfService.
	source        net.IP
	typeOfService int
	// hasReceiveTimestamps is true if the kernel attaches its receive time to each packet (see readPacket).
	// controlBuffer contains the control messages of the latest packet.
	hasReceiveTimestamps bool
	controlBuffer        []byte
}

// Kind returns SocketKindUnprivilegedDatagram or SocketKindRaw, never SocketKindAutomatic.
func (socket *Socket) Kind() SocketKind {
	return socket.kind
}

// EchoIdentifier returns the identifier of this socket's echo messages. On Linux, the kernel assigns it for
// datagram sockets.
func (socket *Socket) EchoIdentifier() uint16 {
	return socket.echoIdentifier
}

// Close closes the socket. A pending call of ReceiveReply then returns an error.
func (socket *Socket) Close() error {
	return socket.connection.Close()
}

func Listen(options ListenOptions) (*Socket, error) {
	if options.IPVersion != 4 && options.IPVersion != 6 {
		return nil, fmt.Errorf("icmp: IP version %d is neither 4 nor 6", options.IPVersion)
	}
	source, err := parseSourceAddress(options.SourceAddress, options.IPVersion)
	if err != nil {
		return nil, err
	}
	if options.TypeOfService < 0 || options.TypeOfService > 255 {
		return nil, fmt.Errorf("icmp: type of service %d is not between 0 and 255", options.TypeOfService)
	}
	socket, err := listenForOptions(options, source)
	if err != nil {
		return nil, err
	}
	setBufferSizes(socket.connection, socketBufferBytes, socketBufferBytes)
	socket.hasReceiveTimestamps = enableReceiveTimestamps(socket.connection)
	socket.controlBuffer = make([]byte, controlBufferBytes)
	err = socket.applyTypeOfService(options.TypeOfService)
	if err != nil {
		_ = socket.Close()
		return nil, err
	}
	socket.source = source
	if options.Interface != nil {
		err = bindConnection(socket.connection, options.IPVersion, options.Interface)
	}
	if err != nil {
		_ = socket.Close()
		return nil, fmt.Errorf("cannot send pings over the network interface %s: %w", options.Interface.Name, err)
	}
	return socket, nil
}

func bindConnection(connection net.PacketConn, ipVersion int, networkInterface *net.Interface) error {
	systemConnection, isSystemConnection := connection.(syscall.Conn)
	if !isSystemConnection {
		return errors.New("the connection does not have a file descriptor")
	}
	raw, err := systemConnection.SyscallConn()
	if err != nil {
		return err
	}
	var bindErr error
	err = raw.Control(func(fileDescriptor uintptr) {
		bindErr = BindToInterface(fileDescriptor, ipVersion, networkInterface)
	})
	return errors.Join(err, bindErr)
}

// applyTypeOfService keeps the default of the system if typeOfService is 0.
func (socket *Socket) applyTypeOfService(typeOfService int) error {
	if typeOfService == 0 {
		return nil
	}
	err := setTypeOfService(socket.connection, socket.ipVersion, typeOfService)
	if err != nil {
		return fmt.Errorf("cannot set the type of service of the pings to %d: %w", typeOfService, err)
	}
	socket.typeOfService = typeOfService
	return nil
}

// WorkingSocketKind tests whether this process may open an IPv4 socket of the kind. For SocketKindAutomatic,
// it returns the kind that Listen selects.
func WorkingSocketKind(kind SocketKind) (SocketKind, error) {
	socket, err := Listen(ListenOptions{IPVersion: 4, SocketKind: kind})
	if err != nil {
		return kind, err
	}
	_ = socket.Close()
	return socket.Kind(), nil
}

// parseSourceAddress returns nil, which means any address, for an empty sourceAddress.
func parseSourceAddress(sourceAddress string, ipVersion int) (net.IP, error) {
	if sourceAddress == "" {
		return nil, nil
	}
	source := net.ParseIP(sourceAddress)
	if source == nil {
		return nil, fmt.Errorf("the source address %q is not an IP address", sourceAddress)
	}
	isIPv4Address := source.To4() != nil
	if isIPv4Address != (ipVersion == 4) {
		return nil, fmt.Errorf("the source address %s is not an IPv%d address, which this probe requires", source, ipVersion)
	}
	return source, nil
}

// listenForOptions opens a socket of the kind that the options require. If the system denies the raw socket
// for router replies, the error contains advice about permissions.
func listenForOptions(options ListenOptions, source net.IP) (*Socket, error) {
	if !options.NeedsRouterReplies {
		return listenWithKind(options.SocketKind, options.IPVersion, source)
	}
	socketKind, err := socketKindForRouterReplies(options.SocketKind)
	if err != nil {
		return nil, err
	}
	socket, err := listenWithKind(socketKind, options.IPVersion, source)
	needsRawSocketPermission := socketKind == SocketKindRaw && isPermissionError(err)
	if needsRawSocketPermission {
		return nil, fmt.Errorf("cannot open the raw socket that receives the responses of the routers (%w). %s",
			err, rawSocketPermissionHint(runtime.GOOS, insideAppSandbox()))
	}
	return socket, err
}

// errRawSocketInsideAppSandbox is returned without an attempt to open the raw socket, because the App Sandbox
// denies raw sockets and records each attempt as a violation.
var errRawSocketInsideAppSandbox = errors.New("the App Store version of Deriba cannot open raw sockets. Remove the setting socket = raw")

func listenWithKind(kind SocketKind, ipVersion int, source net.IP) (*Socket, error) {
	switch kind {
	case SocketKindUnprivilegedDatagram:
		return listenUnprivilegedDatagram(ipVersion, source)
	case SocketKindRaw:
		if insideAppSandbox() {
			return nil, errRawSocketInsideAppSandbox
		}
		return listenRaw(ipVersion, source)
	case SocketKindAutomatic:
		return listenAutomatic(ipVersion, source)
	}
	return nil, fmt.Errorf("icmp: unknown socket kind %v", kind)
}

// listenAutomatic opens an unprivileged datagram socket. It tries a raw socket only if the system does not
// permit or support datagram sockets. It returns other errors unchanged, because a raw socket would fail for
// the same reason, for example with a source address that the computer does not have.
func listenAutomatic(ipVersion int, source net.IP) (*Socket, error) {
	datagramSocket, datagramErr := listenUnprivilegedDatagram(ipVersion, source)
	if datagramErr == nil {
		return datagramSocket, nil
	}
	isSandboxed := insideAppSandbox()
	if !rawFallbackIsAllowed(datagramErr, isSandboxed) {
		if isSandboxed && isPermissionError(datagramErr) {
			return nil, fmt.Errorf("%w. %s", datagramErr, PermissionHint())
		}
		return nil, datagramErr
	}
	rawSocket, rawErr := listenRaw(ipVersion, source)
	if rawErr == nil {
		return rawSocket, nil
	}
	err := fmt.Errorf("cannot open an unprivileged datagram socket (%w) or a raw socket (%w)", datagramErr, rawErr)
	if !isPermissionError(rawErr) {
		return nil, err
	}
	return nil, fmt.Errorf("%w. %s", err, PermissionHint())
}

// rawFallbackIsAllowed returns true if a raw socket may be tried after datagramErr.
func rawFallbackIsAllowed(datagramErr error, isSandboxed bool) bool {
	return !isSandboxed && datagramSocketsAreUnavailable(datagramErr)
}

// appSandboxSocketHint names two entitlements because the sandbox denies ICMP datagram sockets to an app that
// lacks one of them.
const appSandboxSocketHint = "The App Sandbox denied the socket. The App Store version requires the entitlements com.apple.security.network.client and com.apple.security.network.server (see wiki/developers/app-store.md)"

// PermissionHint returns advice for users whose system does not permit ICMP sockets.
func PermissionHint() string {
	return permissionHint(runtime.GOOS, insideAppSandbox())
}

func permissionHint(operatingSystem string, isSandboxed bool) string {
	if isSandboxed {
		return appSandboxSocketHint
	}
	if operatingSystem == "darwin" {
		return "macOS permits unprivileged ICMP datagram sockets for all users. Check whether a security program on this Mac blocks ICMP for Deriba"
	}
	return "Run `sudo sysctl -w net.ipv4.ping_group_range='0 2147483647'` to allow unprivileged ICMP sockets until the next restart, and add this setting to /etc/sysctl.d to allow them permanently. As an alternative, you can allow raw sockets for Deriba with `sudo setcap cap_net_raw+ep $(command -v deriba)`"
}

// randomEchoIdentifier uses the clock if random bytes cannot be read.
func randomEchoIdentifier() uint16 {
	var randomBytes [2]byte
	_, err := rand.Read(randomBytes[:])
	if err != nil {
		return uint16(time.Now().UnixNano())
	}
	return binary.BigEndian.Uint16(randomBytes[:])
}

// listenRaw opens a raw ICMP socket, which receives all ICMP packets on the host.
func listenRaw(ipVersion int, source net.IP) (*Socket, error) {
	network := "ip4:icmp"
	address := "0.0.0.0"
	if ipVersion == 6 {
		network = "ip6:ipv6-icmp"
		address = "::"
	}
	if source != nil {
		address = source.String()
	}
	connection, err := net.ListenPacket(network, address)
	if err != nil {
		// %w lets callers find the errno inside the *net.OpError with errors.Is.
		return nil, fmt.Errorf("raw ICMP socket: %w", err)
	}
	socket := &Socket{
		connection:     connection,
		kind:           SocketKindRaw,
		ipVersion:      ipVersion,
		echoIdentifier: randomEchoIdentifier(),
	}
	return socket, nil
}

func (socket *Socket) SendEchoRequest(destination net.IPAddr, sequenceNumber uint16, payload []byte) error {
	messageType := typeEchoRequestIPv4
	if socket.ipVersion == 6 {
		messageType = typeEchoRequestIPv6
	}
	if socket.ipVersion == 4 && destination.IP.To4() == nil {
		return fmt.Errorf("icmp: %s is not an IPv4 address", destination.String())
	}
	request := echoMessage{
		messageType:    messageType,
		identifier:     socket.echoIdentifier,
		sequenceNumber: sequenceNumber,
		payload:        payload,
	}
	// WriteTo accepts only a *net.UDPAddr on a datagram socket and only a *net.IPAddr on a raw socket. The zone
	// of a link-local IPv6 address selects its interface.
	var address net.Addr = &net.IPAddr{IP: destination.IP, Zone: destination.Zone}
	if socket.kind == SocketKindUnprivilegedDatagram {
		address = &net.UDPAddr{IP: destination.IP, Zone: destination.Zone}
	}
	_, err := socket.connection.WriteTo(request.marshal(), address)
	return err
}

// ipAddressOf returns the IP address of a packet's sender, which is a *net.IPAddr on a raw socket and a
// *net.UDPAddr on a datagram socket.
func ipAddressOf(sender net.Addr) net.IP {
	switch typedSender := sender.(type) {
	case *net.IPAddr:
		return typedSender.IP
	case *net.UDPAddr:
		return typedSender.IP
	}
	return nil
}
