// Package probe measures round-trip times. A Sampling pings each target at its own interval until it is
// stopped. Measure sends a fixed number of pings to each target.
//
// The probe types TCPPing, DNS and Curl have the names of the corresponding SmokePing probes. Package config
// translates the SmokePing names of the probes that send echo requests, so that users can use existing
// SmokePing configurations without changes.
//
//	ICMP, ICMPv6    native echo requests, without an external program
//	TCPPing         time to complete a TCP connection
//	DNS             time until the response to a DNS query arrives
//	Curl            time to fetch a URL completely with Go's HTTP client
//	Traceroute,     native echo requests to the target and to each router
//	Traceroute6     along the path, as mtr sends them
//
// The hops of a route are the routers that forward the packets to the target.
package probe

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

// Target is one host to measure. Settings contains the values that the target overrides, for example "port"
// for TCPPing.
type Target struct {
	Identifier string
	Host       string
	Settings   Settings
}

type SettingDescription struct {
	Name             string
	SettableOnTarget bool   // false if allowed only in the probe section
	DefaultValue     string // "" if the setting does not have a default
	Unit             string // "seconds", "bytes", or "" for values without a unit
	Meaning          string
	// selectsMeasurement is true if a different value changes what is measured, for example the TCP port, but
	// not the timeout.
	selectsMeasurement bool
}

type TypeDescription struct {
	Type     string
	Summary  string
	Settings []SettingDescription
	// MeasuresHops is true for the probe types that also measure the routers along the path to each target.
	MeasuresHops bool
	// IPVersion is 4 or 6 for the probe types that send echo requests, and 0 for types that support both
	// versions, such as TCPPing. ICMP and Traceroute have the value 4, but use IPv6 if necessary with ipversion
	// = auto.
	IPVersion int
	// DefaultInterval is the time between two pings of the daemon to a target if the configuration does not
	// specify it.
	DefaultInterval time.Duration
}

// TargetSettingNames returns the settings that can be set per target, in the order of Settings.
func (description TypeDescription) TargetSettingNames() []string {
	var names []string
	for _, setting := range description.Settings {
		if setting.SettableOnTarget {
			names = append(names, setting.Name)
		}
	}
	return names
}

type probeType struct {
	description TypeDescription
	// method describes a ping of this type in the notes of a measurement, such as "TCP connect". It is empty for
	// types that send echo requests, because their notes describe the sockets instead.
	method string
	// readTarget checks and converts the settings of one target. The argument settings already combines the
	// settings of the probe with those of the target.
	readTarget func(settings Settings, host string) (*samplingTarget, error)
}

// readTargets checks the settings of a probe and its targets, and returns the converted settings of each
// target.
func (selectedType probeType) readTargets(probeSettings Settings, targets []Target) ([]*samplingTarget, error) {
	err := selectedType.description.checkSettingNames(probeSettings, targets)
	if err != nil {
		return nil, err
	}
	// The settings of the probe section are checked first without a target. The error then refers to the probe
	// section instead of the first target, and probes without targets are checked as well.
	_, err = selectedType.readTarget(probeSettings, "")
	if err != nil {
		return nil, err
	}
	var settingsOfTargets []*samplingTarget
	for _, target := range targets {
		settings, err := selectedType.readTarget(probeSettings.overlaidWith(target.Settings), target.Host)
		if err != nil {
			return nil, forTarget(target.Identifier, err)
		}
		settingsOfTargets = append(settingsOfTargets, settings)
	}
	return settingsOfTargets, nil
}

// allProbeTypes uses the order of the table in the package documentation.
func allProbeTypes() []probeType {
	return []probeType{
		icmpProbeType("ICMP", 4),
		icmpProbeType("ICMPv6", 6),
		tcpPingProbeType(),
		dnsProbeType(),
		curlProbeType(),
		tracerouteProbeType("Traceroute", 4),
		tracerouteProbeType("Traceroute6", 6),
	}
}

// probeTypesByName does not need a lock, because it does not change after initialization.
var probeTypesByName = indexProbeTypesByName(allProbeTypes())

func indexProbeTypesByName(probeTypes []probeType) map[string]probeType {
	typesByName := map[string]probeType{}
	for _, entry := range probeTypes {
		typesByName[entry.description.Type] = entry
	}
	return typesByName
}

// IsTypeName returns true if name is a probe type. Names in configuration files are case-sensitive, as in
// SmokePing.
func IsTypeName(name string) bool {
	_, exists := probeTypesByName[name]
	return exists
}

// CanonicalTypeNameIgnoringCase returns the spelling of the probe type for a name from the command line, such
// as TCPPing for "tcpping". The second result is false if the probe type does not exist.
func CanonicalTypeNameIgnoringCase(name string) (string, bool) {
	for _, candidate := range TypeNames() {
		if strings.EqualFold(candidate, name) {
			return candidate, true
		}
	}
	return name, false
}

// lookupType returns an error with a suggestion and the list of known types if the name is unknown.
func lookupType(name string) (probeType, error) {
	selectedType, exists := probeTypesByName[name]
	if !exists {
		typeNames := TypeNames()
		return probeType{}, fmt.Errorf("unknown probe type %q%s. The available types are %s",
			name, suggest.DidYouMean(name, typeNames), textfmt.JoinWithConjunction(typeNames, "and"))
	}
	return selectedType, nil
}

// TypeNames returns the names of the probe types in alphabetical order.
func TypeNames() []string {
	return slices.Sorted(maps.Keys(probeTypesByName))
}

func DescribeType(name string) (TypeDescription, error) {
	selectedType, err := lookupType(name)
	if err != nil {
		return TypeDescription{}, err
	}
	return selectedType.description, nil
}

// DescribeKnownType returns the documentation of a probe type. It panics for an unknown name, so the name
// must come from TypeNames or from a loaded configuration.
func DescribeKnownType(name string) TypeDescription {
	description, err := DescribeType(name)
	if err != nil {
		panic(fmt.Sprintf("invariant: a configuration and TypeNames contain only known probe types, but the probe type is %q", name))
	}
	return description
}

// ValidateSettings checks the settings of a probe and its targets without measuring. Errors about a single
// setting have the type *SettingError, which contains the name of the setting.
func ValidateSettings(probeTypeName string, probeSettings Settings, targets []Target) error {
	selectedType, err := lookupType(probeTypeName)
	if err != nil {
		return err
	}
	_, err = selectedType.readTargets(probeSettings, targets)
	return err
}
