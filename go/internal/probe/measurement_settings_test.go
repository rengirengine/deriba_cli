package probe

import (
	"maps"
	"testing"
)

func TestTheSettingsThatDecideWhatIsMeasured(t *testing.T) {
	cases := []struct {
		probeType      string
		probeSettings  Settings
		targetSettings Settings
		want           map[string]string
	}{
		{"ICMP", Settings{"timeout": "3"}, nil, map[string]string{"packetsize": "56", "tos": "0"}},
		{"Traceroute", Settings{"sourceaddress": "192.0.2.1", "maxhops": "9"}, nil,
			map[string]string{"packetsize": "56", "tos": "0", "sourceaddress": "192.0.2.1"}},
		{"TCPPing", Settings{"port": "443"}, nil, map[string]string{"port": "443"}},
		{"TCPPing", Settings{"port": "443"}, Settings{"port": "8443"}, map[string]string{"port": "8443"}},
		{"DNS", nil, Settings{"lookup": "example.com"},
			map[string]string{"lookup": "example.com", "recordtype": "A", "port": "53", "protocol": "udp", "require_noerror": "no"}},
		{"Curl", Settings{"urlformat": "https://user:password@%host%:8080/health?token=secret", "agent": "Mozilla"}, nil,
			map[string]string{"urlformat": "https://%host%:8080/health", "follow_redirects": "no"}},
		{"an unknown type", Settings{"port": "443"}, nil, map[string]string{}},
	}
	for _, testCase := range cases {
		got := MeasurementSettings(testCase.probeType, testCase.probeSettings, testCase.targetSettings)
		if !maps.Equal(got, testCase.want) {
			t.Errorf("%s with %v and %v: got %v, want %v", testCase.probeType, testCase.probeSettings, testCase.targetSettings, got, testCase.want)
		}
	}
}

func TestAURLWithoutItsSecrets(t *testing.T) {
	for pageURL, want := range map[string]string{
		"http://example.com":                              "http://example.com",
		"http://example.com?token=secret":                 "http://example.com",
		"http://example.com/health#secret":                "http://example.com/health",
		"https://user:pass@word@example.com:8080/a/b?c=/": "https://example.com:8080/a/b",
		"https://example.com/@user/page":                  "https://example.com/@user/page",
		"http://[2001:db8::1%25en0]/":                     "http://[2001:db8::1%25en0]/",
		"443":                                             "443",
	} {
		if got := withoutSecrets(pageURL); got != want {
			t.Errorf("%s: got %s, want %s", pageURL, got, want)
		}
	}
}
