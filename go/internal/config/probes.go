package config

// This file builds the probes of *** Probes *** and the probes that targets use without a section. Probes are
// validated after the targets, because both contain settings of the probe.

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"deriba/internal/probe"
	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

// ignoredProbeSettings lists settings that Deriba ignores with a warning, by the type name in the
// configuration. The values are the reasons. SmokePing requires binary for the probes that run external
// programs, so shared files must contain it.
var ignoredProbeSettings = map[string]map[string]string{
	"FPing":       ignoredFPingSettings,
	"FPing6":      ignoredFPingSettings,
	"ICMP":        ignoredEchoSettings,
	"ICMPv6":      ignoredEchoSettings,
	"Traceroute":  ignoredEchoSettings,
	"Traceroute6": ignoredEchoSettings,
	"DNS": {
		"binary": "the DNS probe sends the queries without the program dig",
		"forks":  reasonToIgnoreForks,
	},
	"TCPPing": {
		"binary":        "the TCPPing probe opens the connections without the program tcpping",
		"tcptraceroute": "the TCPPing probe opens the connections without the program tcptraceroute",
		"forks":         reasonToIgnoreForks,
	},
	"Curl": {
		"binary": "the Curl probe loads the page without the program curl",
		"forks":  reasonToIgnoreForks,
	},
}

var ignoredFPingSettings = map[string]string{
	"binary":      "the FPing and FPing6 probes send the echo requests without the program fping",
	"blazemode":   "the FPing and FPing6 probes do not send an additional first ping whose result they discard",
	"usestdout":   "the FPing and FPing6 probes send the echo requests without the program fping",
	"mininterval": reasonToIgnoreMinimumInterval,
}

var ignoredEchoSettings = map[string]string{
	"mininterval": reasonToIgnoreMinimumInterval,
}

const (
	reasonToIgnoreForks           = "the probes measure all targets at the same time in one process"
	reasonToIgnoreMinimumInterval = "the probes choose the time between the pings to different targets themselves"
)

// nativeProbeType converts SmokePing's names FPing and FPing6 to ICMP and ICMPv6. Other names remain
// unchanged.
func nativeProbeType(typeName string) string {
	switch typeName {
	case "FPing":
		return "ICMP"
	case "FPing6":
		return "ICMPv6"
	}
	return typeName
}

func probeSettingNames(typeName string) []string {
	var names []string
	for _, setting := range probe.DescribeKnownType(typeName).Settings {
		names = append(names, setting.Name)
	}
	return names
}

// probeValues are the values of a probe section. variables contains step, pings and paceVariables, settings
// contains the rest.
type probeValues struct {
	settings  map[string]ResolvedValue
	variables map[string]ResolvedValue
}

func newProbeValues() probeValues {
	return probeValues{
		settings:  map[string]ResolvedValue{},
		variables: map[string]ResolvedValue{},
	}
}

func (builder *configurationBuilder) buildProbes() {
	section, exists := builder.sections["Probes"]
	if !exists {
		return
	}
	for _, variable := range section.variables {
		builder.fail(variable.position, "the setting %q does not belong to a probe. Move it below the name of a probe, such as + ICMP", variable.name)
	}
	builder.noRows(section, "Probes")
	for _, probeSection := range section.children {
		builder.buildProbeSection(probeSection)
	}
}

// buildProbeSection adds one probe for a + section, or one per ++ subsection if there are any.
func (builder *configurationBuilder) buildProbeSection(section *rawNode) {
	if !probe.IsTypeName(nativeProbeType(section.name)) {
		builder.fail(section.position, "unknown probe type %q%s. The available types are %s",
			section.name, suggest.DidYouMean(section.name, probe.TypeNames()), textfmt.JoinWithConjunction(probe.TypeNames(), "and"))
		return
	}
	builder.noRows(section, "Probes."+section.name)
	values := builder.readProbeValues(section, section.name, probeValues{}, "")
	if len(section.children) == 0 {
		builder.addProbe(builder.newProbeInstance(section.name, section.name, section.position, values))
		return
	}
	for _, subprobeSection := range section.children {
		builder.noRows(subprobeSection, "Probes."+section.name+"."+subprobeSection.name)
		for _, deeperSection := range subprobeSection.children {
			builder.fail(deeperSection.position, "the section %q is one level too deep. In *** Probes ***, all names must begin with + or ++",
				deeperSection.name)
		}
		subprobeValues := builder.readProbeValues(subprobeSection, section.name, values, section.name)
		builder.addProbe(builder.newProbeInstance(subprobeSection.name, section.name, subprobeSection.position, subprobeValues))
		builder.probesWithSubprobes[section.name] = append(builder.probesWithSubprobes[section.name], subprobeSection.name)
	}
}

// readProbeValues reads the values of a probe section or subprobe section. Subprobes inherit parentValues.
// Ignored settings cause a warning and are omitted.
func (builder *configurationBuilder) readProbeValues(section *rawNode, typeName string, parentValues probeValues, parentName string) probeValues {
	values := newProbeValues()
	for name, value := range parentValues.settings {
		values.settings[name] = value.asInheritedFrom(parentName)
	}
	for name, value := range parentValues.variables {
		values.variables[name] = value.asInheritedFrom(parentName)
	}
	probeType := nativeProbeType(typeName)
	settingNames := probeSettingNames(probeType)
	for _, variable := range section.variables {
		variable = builder.limitTimeout(variable)
		reasonToIgnore, isIgnored := ignoredProbeSettings[typeName][variable.name]
		switch {
		case isIgnored:
			builder.warn(variable.position, "Deriba ignores %q, because %s", variable.name, reasonToIgnore)
		case variable.name == "offset":
			builder.warnAboutOffset(variable)
		case variable.name == "hostinterval":
			builder.warnAboutHostInterval(variable)
		case variable.name == "step" || variable.name == "pings":
			values.variables[variable.name] = setHere(variable)
		case slices.Contains(paceVariables, variable.name):
			builder.checkPaceVariable(variable)
			values.variables[variable.name] = setHere(variable)
		case slices.Contains(settingNames, variable.name):
			values.settings[variable.name] = setHere(variable)
		default:
			builder.fail(variable.position, "%s", probe.DescribeUnknownSetting(probeType, variable.name, slices.Concat(settingNames, paceVariables)))
		}
	}
	builder.warnAboutRouteInterval(values.variables, probeType)
	return values
}

// newProbeInstance expects the type name as written in the configuration. Like fping, an FPing probe with an
// IPv6 source address uses IPv6.
func (builder *configurationBuilder) newProbeInstance(name string, typeName string, position Position, values probeValues) *ProbeInstance {
	probeType := nativeProbeType(typeName)
	if typeName == "FPing" {
		useEitherIPVersion(values.settings)
		sourceAddress := net.ParseIP(values.settings["sourceaddress"].Value)
		if sourceAddress != nil && sourceAddress.To4() == nil {
			probeType = "ICMPv6"
		}
	}
	instance := &ProbeInstance{
		name:      name,
		Type:      probeType,
		Settings:  values.settings,
		variables: values.variables,
		position:  position,
	}
	builder.resolveStep(instance)
	return instance
}

// useEitherIPVersion sets ipversion = auto for an FPing probe, because fping measures IPv4 and IPv6 hosts,
// whereas the default of ICMP is IPv4. It changes nothing if ipversion or sourceaddress is set. A source
// address cannot be combined with auto.
func useEitherIPVersion(settings map[string]ResolvedValue) {
	_, setsIPVersion := settings["ipversion"]
	_, setsSourceAddress := settings["sourceaddress"]
	if setsIPVersion || setsSourceAddress {
		return
	}
	settings["ipversion"] = defaultValue("auto", "FPing measures hosts over IPv4 and IPv6")
}

func (builder *configurationBuilder) addProbe(instance *ProbeInstance) {
	existing, exists := builder.configuration.Probes[instance.name]
	if exists {
		builder.fail(instance.position, "the probe %q is already defined at %v. Combine the two sections, or define two probes with different names "+
			"in ++ sections", instance.name, existing.position)
		return
	}
	builder.configuration.Probes[instance.name] = instance
}

// probeForTarget returns the probe that `probe = name` refers to. It creates the probe if the name is a probe
// type without a section. Invalid names cause one error, regardless of the number of targets.
func (builder *configurationBuilder) probeForTarget(probeName string, position Position) (*ProbeInstance, bool) {
	instance, exists := builder.configuration.Probes[probeName]
	if exists {
		return instance, true
	}
	if builder.reportedProbeNames[probeName] {
		return nil, false
	}
	builder.reportedProbeNames[probeName] = true
	subprobeNames, hasSubprobes := builder.probesWithSubprobes[probeName]
	if hasSubprobes {
		builder.fail(position, "targets cannot use the probe %s directly, because its section has subsections. Write the name of a subsection instead (%s)",
			probeName, strings.Join(subprobeNames, ", "))
		return nil, false
	}
	if probe.IsTypeName(nativeProbeType(probeName)) {
		implicitInstance := builder.newProbeInstance(probeName, probeName, Position{}, newProbeValues())
		implicitInstance.isImplicit = true
		builder.configuration.Probes[probeName] = implicitInstance
		return implicitInstance, true
	}
	candidates := slices.Concat(builder.configuration.ProbeNames(), probe.TypeNames())
	builder.fail(position, "unknown probe %q%s. Run `deriba probes` to see the available probes", probeName, suggest.DidYouMean(probeName, candidates))
	return nil, false
}

func (builder *configurationBuilder) validateProbes() {
	for _, probeName := range builder.configuration.ProbeNames() {
		builder.validateProbe(builder.configuration.Probes[probeName])
	}
}

// validateProbe checks the settings of a probe and of its targets. The error refers to the line of the
// invalid setting.
func (builder *configurationBuilder) validateProbe(instance *ProbeInstance) {
	targets := builder.configuration.probedTargets(instance)
	err := probe.ValidateSettings(instance.Type, instance.probeSettings(), targets)
	if err == nil {
		return
	}
	position := instance.position
	message := err.Error()
	var settingError *probe.SettingError
	if errors.As(err, &settingError) {
		position = builder.settingErrorPosition(settingError, instance)
		message = settingError.Problem
	}
	// Without a position, the message must name the probe. This happens for probes without a section.
	if position.File == "" {
		message = fmt.Sprintf("probe %s: %s", instance.name, message)
	}
	builder.fail(position, "%s", message)
}

// settingErrorPosition returns the line of the invalid setting in the target or in the probe section. If the
// setting is not written there, it returns the line of the section.
func (builder *configurationBuilder) settingErrorPosition(settingError *probe.SettingError, instance *ProbeInstance) Position {
	if settingError.TargetIdentifier == "" {
		probeValue, isSet := instance.Settings[settingError.SettingName]
		if isSet {
			return probeValue.position
		}
		return instance.position
	}
	for _, target := range builder.configuration.TargetsOfProbe(instance.name) {
		if target.Identifier != settingError.TargetIdentifier {
			continue
		}
		targetValue, isSet := target.effective[settingError.SettingName]
		if isSet && targetValue.position.File != "" {
			return targetValue.position
		}
		return target.position
	}
	return instance.position
}
