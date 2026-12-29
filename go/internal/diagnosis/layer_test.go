package diagnosis

import (
	"testing"

	"deriba/internal/probe"
)

func TestTheAddressDecidesTheLayer(t *testing.T) {
	home := []string{"192.168.1.1", "fe80::1%en0"}
	cases := []struct {
		host             string
		address          string
		gatewayAddresses []string
		want             Layer
	}{
		{"_gateway", "192.168.1.1", home, LayerRouter},
		// The gateway address is unknown.
		{"_gateway", "192.168.1.1", nil, LayerRouter},
		{"_gateway", "", nil, LayerRouter},
		{"192.168.1.1", "192.168.1.1", home, LayerRouter},
		{"192.168.1.1", "", home, LayerRouter},
		{"fe80::1", "fe80::1", home, LayerRouter},
		{"router.example.com", "192.168.1.1", home, LayerRouter},
		// The router at home is not the gateway of another network.
		{"192.168.1.1", "192.168.1.1", []string{"10.0.0.1"}, LayerLocalNetwork},
		{"nas.example.com", "192.168.1.20", home, LayerLocalNetwork},
		{"fritz.box", "192.168.178.1", home, LayerLocalNetwork},
		// The name is that of a router, but the address is public.
		{"fritz.box", "203.0.113.7", home, LayerInternet},
		{"router", "203.0.113.7", home, LayerInternet},
		{"example.com", "203.0.113.7", home, LayerInternet},
		{"example.com", "2001:db8::7", home, LayerInternet},
		{"example.com", "127.0.0.1", home, LayerThisComputer},
		// A gateway can have a public address.
		{"203.0.113.1", "203.0.113.1", []string{"203.0.113.1"}, LayerRouter},
	}
	for _, testCase := range cases {
		if got := LayerOf(testCase.host, testCase.address, testCase.gatewayAddresses); got != testCase.want {
			t.Errorf("LayerOf(%q, %q, %q) = %q, want %q", testCase.host, testCase.address, testCase.gatewayAddresses, got, testCase.want)
		}
	}
}

func TestTheHostDecidesTheLayerWithoutAnAddress(t *testing.T) {
	cases := map[string]Layer{
		"192.168.1.20":         LayerLocalNetwork,
		"10.0.0.7":             LayerLocalNetwork,
		"172.16.4.1":           LayerLocalNetwork,
		"169.254.10.2":         LayerLocalNetwork,
		"fe80::1%en0":          LayerLocalNetwork,
		"fd12:3456::1":         LayerLocalNetwork,
		"[fd12:3456::1]":       LayerLocalNetwork,
		"nas":                  LayerLocalNetwork,
		"printer.local":        LayerLocalNetwork,
		"NAS.Home.Arpa.":       LayerLocalNetwork,
		"router.lan":           LayerLocalNetwork,
		"1.1.1.1":              LayerInternet,
		"2606:4700:4700::1111": LayerInternet,
		"::ffff:8.8.8.8":       LayerInternet,
		// The addresses of carrier-grade NAT belong to the provider.
		"100.64.0.1":      LayerInternet,
		"example.com":     LayerInternet,
		"local.example":   LayerInternet,
		"127.0.0.1":       LayerThisComputer,
		"::1":             LayerThisComputer,
		"localhost":       LayerThisComputer,
		"app.localhost":   LayerThisComputer,
		"::ffff:10.0.0.1": LayerLocalNetwork,
		"fritz.box":       LayerRouter,
		"FRITZ.box.":      LayerRouter,
		"speedport.ip":    LayerRouter,
		"easy.box":        LayerRouter,
		"kabel.box":       LayerRouter,
		"homerouter.cpe":  LayerRouter,
		"router.asus.com": LayerRouter,
		"tplinkwifi.net":  LayerRouter,
		"routerlogin.net": LayerRouter,

		"www.asusrouter.com":   LayerRouter,
		"mafreebox.freebox.fr": LayerRouter,
		// Routers assign such names to the devices in their network.
		"nas.fritz.box": LayerLocalNetwork,
		// Similar names are public.
		"music.box":    LayerInternet,
		"notfritz.box": LayerInternet,
		"www.asus.com": LayerInternet,
	}
	for host, want := range cases {
		if got := LayerOf(host, "", nil); got != want {
			t.Errorf("LayerOf(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestTheHostOfTheGatewayIsThatOfTheProbes(t *testing.T) {
	if gatewayHost != probe.GatewayHost {
		t.Errorf("gatewayHost = %q, and the probes use %q", gatewayHost, probe.GatewayHost)
	}
}
