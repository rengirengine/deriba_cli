package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestFindProxyWrapper(t *testing.T) {
	cases := []struct {
		environment map[string]string
		want        proxyWrapper
		found       bool
	}{
		{map[string]string{"LD_PRELOAD": "/usr/lib/torsocks/libtorsocks.so"}, proxyWrapper{name: "torsocks", variable: "LD_PRELOAD"}, true},
		{map[string]string{"LD_PRELOAD": "libproxychains.so.4"}, proxyWrapper{name: "proxychains", variable: "LD_PRELOAD"}, true},
		{map[string]string{"DYLD_INSERT_LIBRARIES": "/opt/homebrew/Cellar/torsocks/2.4.0/lib/torsocks/libtorsocks.dylib"},
			proxyWrapper{name: "torsocks", variable: "DYLD_INSERT_LIBRARIES"}, true},
		{map[string]string{"LD_PRELOAD": "/usr/lib/libTorSocks.so"}, proxyWrapper{name: "torsocks", variable: "LD_PRELOAD"}, true},
		{map[string]string{"LD_PRELOAD": "/usr/lib/libeatmydata.so"}, proxyWrapper{}, false},
		{map[string]string{"ALL_PROXY": "socks5://127.0.0.1:9050"}, proxyWrapper{}, false},
		{map[string]string{}, proxyWrapper{}, false},
	}
	for _, testCase := range cases {
		got, found := findProxyWrapper(func(name string) string { return testCase.environment[name] })
		if got != testCase.want || found != testCase.found {
			t.Errorf("environment %v: findProxyWrapper = %+v, %v; want %+v, %v", testCase.environment, got, found, testCase.want, testCase.found)
		}
	}
}

func TestDoctorNotesAProxyInTheEnvironment(t *testing.T) {
	environment := map[string]string{"https_proxy": "http://proxy.example:3128"}
	section := checkNetwork(&invocation{environment: func(name string) string { return environment[name] }}, nil)
	want := "The environment variable https_proxy contains the address of a proxy for programs such as curl. Deriba does not use this proxy, because the probes measure the direct path to the targets."
	if !slices.Contains(section.notes, want) || section.hasProblem() {
		t.Fatalf("notes %q, want %q without a problem:\n%s", section.notes, want, formatItems(section.items))
	}
	if note := proxyVariableNote(func(string) string { return "" }); note != "" {
		t.Fatalf("an environment without a proxy has the note %q", note)
	}
}

func TestPingNotesAProxyWrapper(t *testing.T) {
	portSetting := fmt.Sprintf("port=%d", localTCPListener(t))
	environment := map[string]string{"HOME": t.TempDir(), "LD_PRELOAD": "/usr/lib/torsocks/libtorsocks.so"}
	result := runWithEnvironment(environment, "ping", "--probe", "TCPPing", "--set", portSetting, "--count", "1", "127.0.0.1")
	requireSuccess(t, result)
	want := "(Deriba was started through torsocks, but the packets may leave this computer directly, " +
		"because Deriba does not measure through Tor or a proxy. Start Deriba without torsocks.)\n"
	if !strings.Contains(result.stdout, want) {
		t.Fatalf("the output does not contain %q:\n%s", want, result.stdout)
	}
	delete(environment, "LD_PRELOAD")
	result = runWithEnvironment(environment, "ping", "--probe", "TCPPing", "--set", portSetting, "--count", "1", "127.0.0.1")
	requireSuccess(t, result)
	if strings.Contains(result.stdout, "torsocks") {
		t.Fatalf("the output names torsocks without the wrapper:\n%s", result.stdout)
	}
}
