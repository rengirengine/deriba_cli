package system

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// printed is a Runner that returns stored outputs.
type printed map[string]string

func (texts printed) Run(_ context.Context, program string, arguments ...string) (string, error) {
	text, isKnown := texts[strings.Join(append([]string{program}, arguments...), " ")]
	if !isKnown {
		return "", errors.New("not found")
	}
	return text, nil
}

// These outputs are from macOS 27.0.1. The addresses were changed.
const (
	servicesOfMacBook = `An asterisk (*) denotes that a network service is disabled.
(1) Thunderbolt Bridge
(Hardware Port: Thunderbolt Bridge, Device: bridge0)

(*) USB LAN
(Hardware Port: USB 10/100/1000 LAN, Device: en7)

(2) Wi-Fi
(Hardware Port: Wi-Fi, Device: en0)

(3) ExampleVPN
(Hardware Port: com.example.vpn, Device: )
`
	infoOfWiFi = `DHCP Configuration
IP address: 192.168.1.50
Subnet mask: 255.255.255.0
Router: 192.168.1.1
Client ID: 
IPv6: Automatic
IPv6 IP address: none
IPv6 Router: none
Wi-Fi ID: 00:00:5e:00:53:01
`
	infoWithoutAddress = `DHCP Configuration
IP address: 169.254.10.20
Subnet mask: 255.255.0.0
Router: (null)
IPv6: Automatic
`
	resolversOfRouter = `DNS configuration

resolver #1
  nameserver[0] : 192.168.1.1
  nameserver[1] : fd00::1
  if_index : 14 (en0)
  flags    : Request A records

resolver #2
  domain   : local
  options  : mdns

DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 192.0.2.53
`
	noProxy = `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
  }
  FTPPassive : 1
}
`
	vpnList = `Available network connection services in the current set (*=enabled):
* (Connected)      3FD1D741-9903-4A9C-A052-DFB0C917B9BB VPN (com.example.vpn) "Example VPN"                [VPN:com.example.vpn]
* (Disconnected)   4FD1D741-9903-4A9C-A052-DFB0C917B9BB VPN (com.example.old) "Old VPN"                    [VPN:com.example.old]
`
)

func macBook() printed {
	return printed{
		"networksetup -listnetworkserviceorder":    servicesOfMacBook,
		"networksetup -getinfo Wi-Fi":              infoOfWiFi,
		"networksetup -getinfo Thunderbolt Bridge": "DHCP Configuration\n\nIPv6: Automatic\n",
		"networksetup -getairportpower en0":        "Wi-Fi Power (en0): On\n",
		"networksetup -getdnsservers Wi-Fi":        "There aren't any DNS Servers set on Wi-Fi.\n",
		"scutil --dns":                             resolversOfRouter,
		"scutil --proxy":                           noProxy,
		"scutil --nc list":                         vpnList,
	}
}

func TestReadSettings(t *testing.T) {
	want := Settings{
		Service: "Wi-Fi", Device: "en0", WiFiDevice: "en0", WiFiIsOn: true,
		Address: "192.168.1.50", Router: "192.168.1.1", UsesDHCP: true, IPv6: "Automatic",
		NameServers: []string{"192.168.1.1", "fd00::1"},
		VPNs: []VPN{
			{ID: "3FD1D741-9903-4A9C-A052-DFB0C917B9BB", Name: "Example VPN", IsConnected: true},
			{ID: "4FD1D741-9903-4A9C-A052-DFB0C917B9BB", Name: "Old VPN"},
		},
	}
	got := ReadSettings(t.Context(), macBook())
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%+v\nwant\n%+v", got, want)
	}
	if !got.IsWiFi() || len(got.ConnectedVPNs()) != 1 {
		t.Errorf("Wi-Fi %v and the connected VPNs %v, want true and one", got.IsWiFi(), got.ConnectedVPNs())
	}
}

func TestReadSettingsWithoutANetwork(t *testing.T) {
	mac := macBook()
	mac["networksetup -getinfo Wi-Fi"] = infoWithoutAddress
	mac["networksetup -getairportpower en0"] = "Wi-Fi Power (en0): Off\n"
	got := ReadSettings(t.Context(), mac)
	if got.Service != "Wi-Fi" || got.Address != "" || got.Router != "" || got.WiFiIsOn || !got.HasOwnAddress {
		t.Errorf("got %+v, want Wi-Fi that is off, with only an address that the computer gave itself", got)
	}
	if got := ReadSettings(t.Context(), printed{}); !reflect.DeepEqual(got, Settings{}) {
		t.Errorf("got %+v on a computer without the programs, want nothing", got)
	}
}

func TestAServiceWithoutARouterIsNotTheConnection(t *testing.T) {
	mac := macBook()
	// This service is a cable to a storage device with a manually entered address.
	mac["networksetup -getinfo Thunderbolt Bridge"] = "Manual Configuration\nIP address: 10.0.0.2\nSubnet mask: 255.255.255.0\nRouter: (null)\nIPv6: Automatic\n"
	if got := ReadSettings(t.Context(), mac); got.Service != "Wi-Fi" || got.Router != "192.168.1.1" {
		t.Errorf("got the service %q, but macOS uses the one with a router", got.Service)
	}
	mac["networksetup -getinfo Wi-Fi"] = infoWithoutAddress
	if got := ReadSettings(t.Context(), mac); got.Service != "Wi-Fi" || !got.HasOwnAddress {
		t.Errorf("got the service %q, want the Wi-Fi whose router is not responding", got.Service)
	}
	mac["networksetup -getinfo Wi-Fi"] = "DHCP Configuration\n\nIPv6: Automatic\n"
	if got := ReadSettings(t.Context(), mac); got.Service != "Thunderbolt Bridge" || got.Address != "10.0.0.2" {
		t.Errorf("got the service %q, want the only one with an address", got.Service)
	}
}

func TestParseNameServersOfAVPN(t *testing.T) {
	servers, isOfVPN := parseNameServers("resolver #1\n  nameserver[0] : 10.2.0.1\n  if_index : 22 (utun4)\n")
	if !reflect.DeepEqual(servers, []string{"10.2.0.1"}) || !isOfVPN {
		t.Errorf("got %q and %v", servers, isOfVPN)
	}
	typed := parseTypedNameServers("1.1.1.1\n2606:4700:4700::1111\n")
	if len(typed) != 2 {
		t.Errorf("got the typed servers %q, want two", typed)
	}
}

func TestParseProxies(t *testing.T) {
	got := parseProxies(`<dictionary> {
  HTTPEnable : 1
  HTTPPort : 8888
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 0
  HTTPSPort : 8888
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : http://proxy.example.com/proxy.pac
}`)
	want := []Proxy{{Kind: ProxyWeb, Host: "127.0.0.1", Port: 8888}, {Kind: ProxyAutomatic, Host: "proxy.example.com", Port: 80}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if host, _ := hostOfAddress("file:///tmp/proxy.pac"); host != "" {
		t.Errorf("got the host %q of a file", host)
	}
}

func TestCommandsRefuseOtherPrograms(t *testing.T) {
	_, err := Commands{}.Run(t.Context(), "sh", "-c", "true")
	if err == nil {
		t.Error("the runner accepted a program that is not in its list")
	}
}
