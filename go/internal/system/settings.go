package system

import (
	"bufio"
	"context"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type Settings struct {
	// Service is the name of the network service that connects the computer, such as "Wi-Fi". Services without a
	// router, such as a cable to a storage device, are used only if no other service has an address. If no
	// service has an address, Service is the first Wi-Fi service. It is empty if the computer has no network
	// hardware.
	Service string
	// Device is the interface of the service, such as "en0".
	Device string
	// WiFiDevice is the interface of the Wi-Fi hardware. It is empty if there is none.
	WiFiDevice string
	WiFiIsOn   bool
	// Address is the IPv4 address of the service. It is empty if the service has no address or only a
	// self-assigned one.
	Address string
	// HasOwnAddress is true if the service has only a self-assigned address, because it did not receive one from
	// the router.
	HasOwnAddress bool
	Router        string
	// UsesDHCP is true if the router assigns the address. Otherwise, it was entered manually.
	UsesDHCP bool
	// IPv6 is "Automatic", "Off", "Manual" or "Link-local only".
	IPv6 string
	// NameServers contains the DNS servers that the computer currently uses.
	NameServers []string
	// NameServersOfVPN is true if the DNS servers belong to a tunnel interface.
	NameServersOfVPN bool
	// TypedNameServers contains the DNS servers that were entered manually for the service. It is empty if the
	// router provides them.
	TypedNameServers []string
	Proxies          []Proxy
	VPNs             []VPN
}

// Proxy is an enabled proxy.
type Proxy struct {
	Kind ProxyKind
	// Host is the host of the proxy, or the host of the configuration URL for ProxyAutomatic.
	Host string
	Port int
}

// ProxyKind is the kind of a proxy. The values are part of the option names of networksetup.
type ProxyKind string

const (
	ProxyWeb       ProxyKind = "webproxy"
	ProxySecureWeb ProxyKind = "securewebproxy"
	ProxySOCKS     ProxyKind = "socksfirewallproxy"
	ProxyAutomatic ProxyKind = "autoproxy"
)

// VPN is a connection in the VPN settings of macOS. Other VPN programs are not listed there.
type VPN struct {
	ID          string
	Name        string
	IsConnected bool
}

func (settings Settings) IsWiFi() bool {
	return settings.Device != "" && settings.Device == settings.WiFiDevice
}

func (settings Settings) ConnectedVPNs() []VPN {
	return slices.DeleteFunc(slices.Clone(settings.VPNs), func(vpn VPN) bool { return !vpn.IsConnected })
}

// ReadSettings reads the settings with the programs of macOS. If a program fails, its fields remain empty and
// the other settings are still returned.
func ReadSettings(ctx context.Context, runner Runner) Settings {
	if _, isReal := runner.(Commands); isReal {
		settings, isLinux := readSettingsOfLinux()
		if isLinux {
			return settings
		}
	}
	var settings Settings
	var services []service
	inParallel(
		func() { services = parseServices(output(ctx, runner, "networksetup", "-listnetworkserviceorder")) },
		func() {
			settings.NameServers, settings.NameServersOfVPN = parseNameServers(output(ctx, runner, "scutil", "--dns"))
		},
		func() { settings.Proxies = parseProxies(output(ctx, runner, "scutil", "--proxy")) },
		func() { settings.VPNs = parseVPNs(output(ctx, runner, "scutil", "--nc", "list")) },
	)
	addresses := make([]addressInfo, len(services))
	var tasks []func()
	for index, service := range services {
		tasks = append(tasks, func() {
			addresses[index] = parseAddressInfo(output(ctx, runner, "networksetup", "-getinfo", service.name))
		})
		if service.isWiFi && settings.WiFiDevice == "" {
			settings.WiFiDevice = service.device
			tasks = append(tasks, func() {
				settings.WiFiIsOn = parseWiFiPower(output(ctx, runner, "networksetup", "-getairportpower", service.device))
			})
		}
	}
	inParallel(tasks...)
	index := slices.IndexFunc(addresses, func(info addressInfo) bool { return info.address != "" && info.router != "" })
	if index < 0 {
		// A self-assigned address shows that the router did not respond to DHCP. On Wi-Fi, this takes precedence
		// over a service with an address but without a router, such as a cable to a storage device.
		index = slices.IndexFunc(addresses, func(info addressInfo) bool { return info.isOwn })
		if index >= 0 && !services[index].isWiFi {
			index = -1
		}
	}
	if index < 0 {
		index = slices.IndexFunc(addresses, func(info addressInfo) bool { return info.address != "" })
	}
	if index < 0 {
		index = slices.IndexFunc(services, func(service service) bool { return service.isWiFi })
	}
	if index < 0 && len(services) > 0 {
		index = 0
	}
	if index < 0 {
		return settings
	}
	settings.Service, settings.Device = services[index].name, services[index].device
	settings.Address, settings.Router = addresses[index].address, addresses[index].router
	settings.HasOwnAddress = addresses[index].isOwn
	settings.UsesDHCP, settings.IPv6 = addresses[index].usesDHCP, addresses[index].ipv6
	settings.TypedNameServers = parseTypedNameServers(output(ctx, runner, "networksetup", "-getdnsservers", settings.Service))
	return settings
}

// ReadTypedNameServers returns the DNS servers that were entered manually for a service.
func ReadTypedNameServers(ctx context.Context, runner Runner, service string) ([]string, error) {
	text, err := runner.Run(ctx, "networksetup", "-getdnsservers", service)
	return parseTypedNameServers(text), err
}

// ReadIPv6 returns the IPv6 setting of a service, as in Settings.IPv6.
func ReadIPv6(ctx context.Context, runner Runner, service string) (string, error) {
	text, err := runner.Run(ctx, "networksetup", "-getinfo", service)
	return parseAddressInfo(text).ipv6, err
}

// HasOwnAddress returns true if a service has only a self-assigned address.
func HasOwnAddress(ctx context.Context, runner Runner, service string) bool {
	return parseAddressInfo(output(ctx, runner, "networksetup", "-getinfo", service)).isOwn
}

func inParallel(tasks ...func()) {
	var group sync.WaitGroup
	for _, task := range tasks {
		group.Go(task)
	}
	group.Wait()
}

func output(ctx context.Context, runner Runner, program string, arguments ...string) string {
	text, err := runner.Run(ctx, program, arguments...)
	if err != nil {
		return ""
	}
	return text
}

// service is a network service of macOS with a device.
type service struct {
	name   string
	device string
	isWiFi bool
}

var (
	serviceName   = regexp.MustCompile(`^\(\d+\) (.+)$`)
	serviceDevice = regexp.MustCompile(`^\(Hardware Port: (.*), Device: (.*)\)$`)
)

// parseServices returns the services in their configured order. It omits disabled services, which have an
// asterisk instead of a number, and services without a device, such as VPNs.
func parseServices(text string) []service {
	var services []service
	name := ""
	for line := range lines(text) {
		if match := serviceName.FindStringSubmatch(line); match != nil {
			name = match[1]
			continue
		}
		match := serviceDevice.FindStringSubmatch(line)
		if match != nil && name != "" && match[2] != "" {
			services = append(services, service{name: name, device: match[2], isWiFi: match[1] == "Wi-Fi" || match[1] == "AirPort"})
		}
		name = ""
	}
	return services
}

type addressInfo struct {
	address  string
	isOwn    bool
	router   string
	usesDHCP bool
	ipv6     string
}

func parseAddressInfo(text string) addressInfo {
	info := addressInfo{usesDHCP: strings.HasPrefix(text, "DHCP Configuration")}
	for line := range lines(text) {
		key, value, _ := strings.Cut(line, ": ")
		switch key {
		case "IP address":
			address, err := netip.ParseAddr(value)
			info.isOwn = err == nil && address.IsLinkLocalUnicast()
			if err == nil && !info.isOwn {
				info.address = value
			}
		case "Router":
			if _, err := netip.ParseAddr(value); err == nil {
				info.router = value
			}
		case "IPv6":
			info.ipv6 = value
		}
	}
	return info
}

func parseWiFiPower(text string) bool {
	return strings.HasSuffix(strings.TrimSpace(text), ": On")
}

var interfaceOfResolver = regexp.MustCompile(`\((\w+)\)$`)

// parseNameServers returns the servers of the first resolver, which macOS asks for all names without a
// specific rule. The second result is true if they belong to a tunnel.
func parseNameServers(text string) ([]string, bool) {
	var servers []string
	isOfVPN := false
	isInFirst := false
	for line := range lines(text) {
		if strings.HasPrefix(line, "resolver #") {
			if isInFirst {
				break
			}
			isInFirst = true
			continue
		}
		key, value, _ := strings.Cut(line, " : ")
		switch {
		case !isInFirst:
		case strings.HasPrefix(key, "nameserver["):
			if _, err := netip.ParseAddr(value); err == nil {
				servers = append(servers, value)
			}
		case strings.TrimSpace(key) == "if_index":
			match := interfaceOfResolver.FindStringSubmatch(value)
			isOfVPN = match != nil && isTunnel(match[1])
		}
	}
	return servers, isOfVPN
}

func isTunnel(device string) bool {
	return strings.HasPrefix(device, "utun") || strings.HasPrefix(device, "ppp") || strings.HasPrefix(device, "ipsec")
}

// parseTypedNameServers ignores lines that are not IP addresses, such as "There aren't any DNS Servers set on
// Wi-Fi."
func parseTypedNameServers(text string) []string {
	var servers []string
	for line := range lines(text) {
		if _, err := netip.ParseAddr(line); err == nil {
			servers = append(servers, line)
		}
	}
	return servers
}

// parseProxies returns the enabled proxies, including those of a VPN or a configuration profile.
func parseProxies(text string) []Proxy {
	values := map[string]string{}
	for line := range lines(text) {
		key, value, hasValue := strings.Cut(line, " : ")
		if hasValue {
			values[key] = value
		}
	}
	var proxies []Proxy
	for _, names := range []struct {
		kind ProxyKind
		name string
	}{{ProxyWeb, "HTTP"}, {ProxySecureWeb, "HTTPS"}, {ProxySOCKS, "SOCKS"}} {
		if values[names.name+"Enable"] != "1" {
			continue
		}
		port, _ := strconv.Atoi(values[names.name+"Port"])
		proxies = append(proxies, Proxy{Kind: names.kind, Host: values[names.name+"Proxy"], Port: port})
	}
	if values["ProxyAutoConfigEnable"] == "1" {
		host, port := hostOfAddress(values["ProxyAutoConfigURLString"])
		proxies = append(proxies, Proxy{Kind: ProxyAutomatic, Host: host, Port: port})
	}
	return proxies
}

// hostOfAddress returns the host and the port of a URL such as "http://127.0.0.1:8080/proxy.pac". The host is
// empty for file URLs.
func hostOfAddress(address string) (string, int) {
	scheme, rest, hasScheme := strings.Cut(address, "://")
	if !hasScheme || scheme != "http" && scheme != "https" {
		return "", 0
	}
	hostAndPort, _, _ := strings.Cut(rest, "/")
	host, portText, err := net.SplitHostPort(hostAndPort)
	if err != nil {
		if scheme == "https" {
			return hostAndPort, 443
		}
		return hostAndPort, 80
	}
	port, _ := strconv.Atoi(portText)
	return host, port
}

var vpnLine = regexp.MustCompile(`^\*?\s*\((\w+)\)\s+([0-9A-F-]{36})\s.*"(.*)"`)

func parseVPNs(text string) []VPN {
	var vpns []VPN
	for line := range lines(text) {
		match := vpnLine.FindStringSubmatch(line)
		if match != nil {
			vpns = append(vpns, VPN{ID: match[2], Name: match[3], IsConnected: match[1] == "Connected"})
		}
	}
	return vpns
}

// lines iterates over the lines of a text without leading and trailing spaces.
func lines(text string) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		scanner := bufio.NewScanner(strings.NewReader(text))
		for scanner.Scan() {
			if !yield(strings.TrimSpace(scanner.Text())) {
				return
			}
		}
	}
}
