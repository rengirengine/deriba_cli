package main

// This file detects wrappers such as torsocks and proxychains. They load a library that redirects the TCP
// connections of a program to Tor or to a proxy.
//
// Deriba cannot measure through them, because they do not forward the packets of the ICMP and DNS probes. On
// Linux, they do not affect Deriba at all, because Deriba does not call the C library whose functions they
// replace. A user who wants to hide the traffic must know this, so Deriba reports the wrapper.

import (
	"fmt"
	"strings"
)

// libraryPreloadVariables contains the environment variables with which the dynamic linker loads additional
// libraries: LD_PRELOAD on Linux and DYLD_INSERT_LIBRARIES on macOS.
var libraryPreloadVariables = []string{"LD_PRELOAD", "DYLD_INSERT_LIBRARIES"}

// proxyWrapperNames contains the wrappers that Deriba detects by the file name of their library, such as
// libtorsocks.so or libproxychains4.dylib.
var proxyWrapperNames = []string{"torsocks", "proxychains"}

type proxyWrapper struct {
	// name is torsocks or proxychains.
	name string
	// variable is the environment variable that contains the path of the library.
	variable string
}

// findProxyWrapper returns the wrapper through which Deriba was started. The second result is false if there
// is none.
func findProxyWrapper(environment func(string) string) (proxyWrapper, bool) {
	for _, variable := range libraryPreloadVariables {
		libraries := strings.ToLower(environment(variable))
		for _, name := range proxyWrapperNames {
			if strings.Contains(libraries, name) {
				return proxyWrapper{name: name, variable: variable}, true
			}
		}
	}
	return proxyWrapper{}, false
}

// describe returns the text for `deriba doctor`.
func (wrapper proxyWrapper) describe() string {
	return fmt.Sprintf("The environment variable %[2]s shows that Deriba was started through %[1]s. "+
		"Deriba cannot measure through Tor or a proxy, because they forward only TCP connections and not the echo requests of the ICMP probes. "+
		"The packets may leave this computer directly, especially on Linux, where Deriba does not call the C library whose functions %[1]s replaces. "+
		"Start Deriba without %[1]s.", wrapper.name, wrapper.variable)
}

// note returns the text above the table of `deriba ping`.
func (wrapper proxyWrapper) note() string {
	return fmt.Sprintf("Deriba was started through %[1]s, but the packets may leave this computer directly, because Deriba does not measure through Tor or a proxy. "+
		"Start Deriba without %[1]s.", wrapper.name)
}

// proxyVariables contains the environment variables with which programs such as curl select a proxy.
var proxyVariables = []string{"ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"}

// proxyVariableNote returns the note of `deriba doctor` about a proxy in the environment, or an empty string.
// The Curl probe of SmokePing uses such a proxy, but the probes of Deriba connect directly to their targets.
func proxyVariableNote(environment func(string) string) string {
	for _, variable := range proxyVariables {
		if environment(variable) != "" {
			return fmt.Sprintf("The environment variable %s contains the address of a proxy for programs such as curl. Deriba does not use this proxy, because the probes measure the direct path to the targets.", variable)
		}
	}
	return ""
}
