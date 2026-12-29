// Package fakemac simulates a Mac for the tests of the repairs. It interprets the commands that the repairs
// run, and its connection fails and recovers like that of a real Mac.
package fakemac

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"deriba/internal/system"
)

// Mac implements system.Runner and system.Checker.
type Mac struct {
	mutex sync.Mutex

	WiFiIsOff bool
	// IsStuck simulates a Wi-Fi connection that does not transfer data until Wi-Fi is turned off and on.
	IsStuck bool
	// StaysStuck prevents the connection from recovering.
	StaysStuck bool
	// NeedsNewAddress simulates a connection that recovers after the DHCP lease is renewed.
	NeedsNewAddress bool
	// TypedNameServers contains the DNS servers that were entered manually in the settings.
	TypedNameServers []string
	// BrokenNameServer simulates a router whose DNS server does not respond.
	BrokenNameServer bool
	// StuckNames simulates a computer that cannot resolve names although the DNS server responds.
	StuckNames bool
	// Proxy is the host and port of a web proxy that does not respond.
	Proxy string
	// ProxyIsOfCompany simulates a proxy that is not in the settings of the service.
	ProxyIsOfCompany bool
	// ProxyWorks makes the proxy respond again.
	ProxyWorks bool
	// BrokenIPv6 simulates an IPv6 failure that lasts until IPv6 is turned off.
	BrokenIPv6 bool
	IPv6       string
	// VPNIsConnected blocks the internet if VPNIsBroken is true.
	VPNIsConnected bool
	VPNIsBroken    bool
	NeedsSignIn    bool
	// TypedAddress simulates a computer with a manually entered IP address.
	TypedAddress bool
	// ProviderIsDown simulates a connection that ends at the router.
	ProviderIsDown bool
	// HasStorageCable simulates a cable to a storage device. This service is listed before Wi-Fi and has an
	// address but no router.
	HasStorageCable bool
	// UsesMicrophone and OpenConnections simulate the activity of the user.
	UsesMicrophone  bool
	OpenConnections string
	// IsHalfAwake simulates a dark wake, in which macOS performs background tasks while the computer sleeps.
	IsHalfAwake bool

	// Refusal is the error that all commands with changes return.
	Refusal error
	// AfterChange is called after each command that changes a setting.
	AfterChange func(command string)
	// Changes contains the commands that changed a setting.
	Changes []string
}

const VPN = "3FD1D741-9903-4A9C-A052-DFB0C917B9BB"

// Router is the address of the router, which is also the DNS server.
const Router = "192.168.1.1"

func (mac *Mac) Run(_ context.Context, program string, arguments ...string) (string, error) {
	command := strings.Join(append([]string{program}, arguments...), " ")
	mac.mutex.Lock()
	text, isQuestion := mac.answer(command)
	if isQuestion {
		mac.mutex.Unlock()
		return text, nil
	}
	mac.Changes = append(mac.Changes, command)
	err := mac.Refusal
	if err == nil {
		err = mac.change(command, arguments)
	}
	mac.mutex.Unlock()
	if mac.AfterChange != nil {
		mac.AfterChange(command)
	}
	return "", err
}

func (mac *Mac) ChangeCommands() []string {
	mac.mutex.Lock()
	defer mac.mutex.Unlock()
	return slices.Clone(mac.Changes)
}

// Set changes the simulated computer while a repair is running.
func (mac *Mac) Set(change func(mac *Mac)) {
	mac.mutex.Lock()
	defer mac.mutex.Unlock()
	change(mac)
}

func (mac *Mac) answer(command string) (string, bool) {
	switch command {
	case "networksetup -listnetworkserviceorder":
		services := "(2) Wi-Fi\n(Hardware Port: Wi-Fi, Device: en0)\n"
		if mac.HasStorageCable {
			services = "(1) Ethernet\n(Hardware Port: Ethernet, Device: en5)\n" + services
		}
		return services, true
	case "networksetup -getinfo Ethernet":
		return "Manual Configuration\nIP address: 10.0.0.2\nSubnet mask: 255.255.255.0\nRouter: (null)\nIPv6: Automatic\n", true
	case "networksetup -getdnsservers Ethernet":
		return "There aren't any DNS Servers set on Ethernet.\n", true
	case "networksetup -getinfo Wi-Fi":
		return mac.addressInfo(), true
	case "networksetup -getairportpower en0":
		return "Wi-Fi Power (en0): " + onOrOff(!mac.WiFiIsOff) + "\n", true
	case "networksetup -getdnsservers Wi-Fi":
		if len(mac.TypedNameServers) == 0 {
			return "There aren't any DNS Servers set on Wi-Fi.\n", true
		}
		return strings.Join(mac.TypedNameServers, "\n") + "\n", true
	case "networksetup -getwebproxy Wi-Fi":
		return "Enabled: " + yesOrNo(mac.Proxy != "" && !mac.ProxyIsOfCompany) + "\nServer: 127.0.0.1\nPort: 8888\n", true
	case "scutil --dns":
		return mac.resolvers(), true
	case "scutil --proxy":
		return mac.proxies(), true
	case "scutil --nc list":
		state := "Disconnected"
		if mac.VPNIsConnected {
			state = "Connected"
		}
		return fmt.Sprintf("* (%s)   %s VPN (com.example.vpn) \"Example VPN\"  [VPN:com.example.vpn]\n", state, VPN), true
	case "pmset -g assertions":
		if mac.UsesMicrophone {
			return "  Resources: audio-in BuiltInMicrophoneDevice\n", true
		}
		return "", true
	case "pmset -g systemstate":
		if mac.IsHalfAwake {
			return "Current System Capabilities are: CPU Network \n", true
		}
		return "Current System Capabilities are: CPU Graphics Audio Network \n", true
	case "netstat -anp tcp":
		return mac.OpenConnections, true
	}
	return "", false
}

func (mac *Mac) addressInfo() string {
	if mac.WiFiIsOff {
		return "DHCP Configuration\n\nIPv6: " + mac.ipv6() + "\n"
	}
	kind := "DHCP Configuration"
	if mac.TypedAddress {
		kind = "Manual Configuration"
	}
	if mac.NeedsNewAddress {
		return kind + "\nIP address: 169.254.10.20\nSubnet mask: 255.255.0.0\nIPv6: " + mac.ipv6() + "\n"
	}
	return kind + "\nIP address: 192.168.1.50\nSubnet mask: 255.255.255.0\nRouter: " + Router + "\nIPv6: " + mac.ipv6() + "\n"
}

func (mac *Mac) ipv6() string {
	if mac.IPv6 == "" {
		return "Automatic"
	}
	return mac.IPv6
}

func (mac *Mac) resolvers() string {
	servers := mac.nameServers()
	device := "14 (en0)"
	if mac.VPNIsConnected {
		device = "22 (utun4)"
	}
	var text strings.Builder
	text.WriteString("resolver #1\n")
	for index, server := range servers {
		fmt.Fprintf(&text, "  nameserver[%d] : %s\n", index, server)
	}
	text.WriteString("  if_index : " + device + "\n")
	return text.String()
}

func (mac *Mac) nameServers() []string {
	if mac.VPNIsConnected {
		return []string{"10.2.0.1"}
	}
	if len(mac.TypedNameServers) > 0 {
		return mac.TypedNameServers
	}
	return []string{Router}
}

func (mac *Mac) proxies() string {
	if mac.Proxy == "" {
		return "<dictionary> {\n}\n"
	}
	return "<dictionary> {\n  HTTPEnable : 1\n  HTTPPort : 8888\n  HTTPProxy : 127.0.0.1\n}\n"
}

var errUnknownCommand = errors.New("the fake computer does not know the command")

func (mac *Mac) change(command string, arguments []string) error {
	switch {
	case command == "networksetup -setairportpower en0 off":
		mac.WiFiIsOff = true
	case command == "networksetup -setairportpower en0 on":
		if mac.WiFiIsOff && !mac.StaysStuck {
			mac.IsStuck = false
		}
		mac.WiFiIsOff = false
	case strings.HasPrefix(command, "networksetup -setdnsservers Wi-Fi "):
		mac.TypedNameServers = slices.Clone(arguments[2:])
		if arguments[2] == "empty" {
			mac.TypedNameServers = nil
		}
	case command == "networksetup -setwebproxystate Wi-Fi off":
		mac.Proxy = ""
	case command == "networksetup -setwebproxystate Wi-Fi on":
		mac.Proxy = "127.0.0.1:8888"
	case command == "networksetup -setv6off Wi-Fi":
		mac.IPv6 = "Off"
	case command == "networksetup -setv6automatic Wi-Fi":
		mac.IPv6 = "Automatic"
	case command == "scutil --nc stop "+VPN:
		mac.VPNIsConnected = false
	case command == "scutil --nc start "+VPN:
		mac.VPNIsConnected = true
	case command == "scutil --renew en0":
		mac.NeedsNewAddress = mac.StaysStuck
	case command == "dscacheutil -flushcache":
	case command == "killall -HUP mDNSResponder":
		mac.StuckNames = false
	case strings.HasPrefix(command, "open http://captive.apple.com/"):
	default:
		return fmt.Errorf("%w: %s", errUnknownCommand, command)
	}
	return nil
}

func (mac *Mac) Check(context.Context, system.Settings) system.Reachability {
	mac.mutex.Lock()
	defer mac.mutex.Unlock()
	if mac.WiFiIsOff || mac.IsStuck || mac.NeedsNewAddress {
		return system.Reachability{Proxies: true}
	}
	pastVPN := !mac.ProviderIsDown && !mac.NeedsSignIn
	internet := pastVPN && (!mac.VPNIsConnected || !mac.VPNIsBroken)
	hasPublicServer := slices.ContainsFunc(mac.nameServers(), func(server string) bool { return server != Router })
	nameServers := internet && (!mac.BrokenNameServer || hasPublicServer)
	return system.Reachability{
		Router:           true,
		Internet:         internet,
		InternetPastVPN:  pastVPN,
		Names:            nameServers && !mac.StuckNames,
		NameServers:      nameServers,
		OtherNameServers: internet,
		Proxies:          mac.Proxy == "" || mac.ProxyWorks,
		NeedsSignIn:      mac.NeedsSignIn,
		BrokenIPv6:       mac.BrokenIPv6 && mac.ipv6() != "Off" && internet,
	}
}

// ProxiesAnswer returns true if ProxyWorks is true.
func (mac *Mac) ProxiesAnswer(context.Context, []system.Proxy) bool {
	mac.mutex.Lock()
	defer mac.mutex.Unlock()
	return mac.ProxyWorks
}

func (mac *Mac) AnswersNames(_ context.Context, servers []string) bool {
	mac.mutex.Lock()
	defer mac.mutex.Unlock()
	return slices.ContainsFunc(servers, func(server string) bool { return server != Router || !mac.BrokenNameServer })
}

func onOrOff(isOn bool) string {
	if isOn {
		return "On"
	}
	return "Off"
}

func yesOrNo(isYes bool) string {
	if isYes {
		return "Yes"
	}
	return "No"
}
