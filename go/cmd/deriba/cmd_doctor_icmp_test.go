package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deriba/internal/config"
)

// rawSocketTestConfiguration contains one Traceroute probe that requests the raw socket and one with the
// automatic choice.
const rawSocketTestConfiguration = `*** Probes ***
+ Traceroute

++ RawHops
socket = raw

++ AutomaticHops

*** Targets ***
+ A
probe = RawHops
host = 192.0.2.1

+ B
probe = AutomaticHops
host = 192.0.2.2
`

// icmpSectionText returns the items of the section as `deriba doctor`
// prints them.
func icmpSectionText(section doctorSection) string {
	var lines []string
	for _, item := range section.items {
		lines = append(lines, "["+item.status.mark()+"] "+item.text)
	}
	return strings.Join(lines, "\n")
}

// homeInvocation returns an invocation whose environment contains only HOME. The doctor recognizes the App
// Sandbox by this path.
func homeInvocation(home string) *invocation {
	return &invocation{environment: func(name string) string {
		if name == "HOME" {
			return home
		}
		return ""
	}}
}

func parseRawSocketTestConfiguration(t *testing.T) *config.Configuration {
	t.Helper()
	configuration, err := config.Parse("test.conf", []byte(rawSocketTestConfiguration), config.LoadOptions{DefaultDataDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return configuration
}

// Inside the App Sandbox, the doctor must not open raw sockets, because the sandbox denies them and records
// each attempt as a violation. The test simulates the sandbox only through HOME, so its sockets are not
// restricted.
func TestDoctorDoesNotOpenRawSocketsInsideTheAppSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the App Sandbox exists on macOS alone")
	}
	home := filepath.Join(t.TempDir(), "Library", "Containers", "org.deriba.test", "Data")
	t.Setenv("HOME", home)
	text := icmpSectionText(checkICMPSockets(homeInvocation(home), parseRawSocketTestConfiguration(t)))
	requireContains(t, text,
		"[--] The App Store version of Deriba uses only unprivileged datagram sockets, because the App Sandbox of macOS denies raw sockets.",
		"[!!] The probe RawHops cannot receive the replies of routers, because the App Store version does not support the setting socket = raw.")
	for _, rawSocketText := range []string{"can open raw sockets", "cannot open raw sockets", "raw ICMP socket", "through raw sockets"} {
		if strings.Contains(text, rawSocketText) {
			t.Fatalf("the doctor opened a raw socket inside the App Sandbox:\n%s", text)
		}
	}
	if !strings.Contains(text, "The probe AutomaticHops can receive") && !strings.Contains(text, "The probe AutomaticHops cannot receive") {
		t.Fatalf("the doctor did not check the probe AutomaticHops:\n%s", text)
	}
}

func TestDoctorChecksRawSocketsOutsideTheAppSandbox(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	text := icmpSectionText(checkICMPSockets(homeInvocation(home), parseRawSocketTestConfiguration(t)))
	if strings.Contains(text, "App Store version") {
		t.Fatalf("the doctor mentions the App Store version outside the App Sandbox:\n%s", text)
	}
	// The results depend on the permissions of the test computer.
	if !strings.Contains(text, "[ok] Deriba can open raw sockets.") && !strings.Contains(text, "[--] Deriba cannot open raw sockets, ") {
		t.Fatalf("the doctor did not check the raw socket:\n%s", text)
	}
	canReceive := "[ok] The probe RawHops can receive the replies of routers through raw sockets."
	cannotReceive := "[!!] The probe RawHops cannot receive the replies of routers: "
	if !strings.Contains(text, canReceive) && !strings.Contains(text, cannotReceive) {
		t.Fatalf("the doctor did not check the raw socket of the probe RawHops:\n%s", text)
	}
}
