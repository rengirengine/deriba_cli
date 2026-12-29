package probe

import (
	"errors"
	"strings"
	"testing"
)

func TestFixedIPVersion(t *testing.T) {
	auto := Settings{"ipversion": "auto"}
	cases := []struct {
		probeType string
		settings  Settings
		host      string
		want      int
	}{
		{"ICMP", nil, "192.0.2.1", 4},
		{"ICMP", auto, "192.0.2.1", 4},
		{"ICMPv6", nil, "2001:db8::1", 6},
		{"ICMPv6", nil, "[fe80::1%en0]", 6},
		{"DNS", nil, "::ffff:192.0.2.53", 4},
		{"ICMP", nil, "www.example.com", 4},
		{"Traceroute6", nil, "www.example.com", 6},
		{"ICMP", auto, "www.example.com", 0},
		{"Curl", nil, "www.example.com", 0},
		{"Missing", nil, "www.example.com", 0},
		{"DNS", Settings{"server": "2001:db8::53"}, "192.0.2.1", 6},
		{"DNS", Settings{"server": "dns.example.com"}, "192.0.2.1", 0},
		{"Curl", Settings{"urlformat": "https://www.example.com/"}, "192.0.2.1", 0},
		{"Curl", Settings{"urlformat": "https://%host%:8443/"}, "2001:db8::1", 6},
	}
	for _, testCase := range cases {
		got := FixedIPVersion(testCase.probeType, testCase.settings, testCase.host)
		if got != testCase.want {
			t.Errorf("%s of %s with %v: version %d, want %d", testCase.probeType, testCase.host, testCase.settings, got, testCase.want)
		}
	}
}

func TestIPVersionSetting(t *testing.T) {
	target := []Target{{Identifier: "a", Host: "192.0.2.1"}}
	for _, probeType := range []string{"ICMP", "Traceroute"} {
		for _, value := range []string{"4", "auto", "AUTO"} {
			if err := ValidateSettings(probeType, Settings{"ipversion": value}, target); err != nil {
				t.Fatalf("%s with ipversion = %s: %v", probeType, value, err)
			}
		}
		err := ValidateSettings(probeType, Settings{"ipversion": "6"}, target)
		var settingError *SettingError
		if !errors.As(err, &settingError) || settingError.SettingName != "ipversion" {
			t.Fatalf("%s with ipversion = 6: %v, want an error about ipversion", probeType, err)
		}
		err = ValidateSettings(probeType, Settings{"ipversion": "auto", "sourceaddress": "192.0.2.10"}, target)
		if !errors.As(err, &settingError) || !strings.Contains(err.Error(), "sourceaddress") {
			t.Fatalf("%s with ipversion = auto and a source address: %v", probeType, err)
		}
	}
	for _, probeType := range []string{"ICMPv6", "Traceroute6", "TCPPing"} {
		if err := ValidateSettings(probeType, Settings{"ipversion": "auto"}, target); err == nil {
			t.Fatalf("%s accepted ipversion", probeType)
		}
	}
}
