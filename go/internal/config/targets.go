package config

// This file builds the tree of *** Targets *** and the values that sections inherit from their parents.

import (
	"maps"
	"slices"
	"strings"

	"deriba/internal/probe"
	"deriba/internal/suggest"
)

// targetVariables have an effect. targetIgnoredVariables are variables of SmokePing that Deriba accepts and
// ignores. Target sections inherit targetInheritedVariables and the probe settings that are allowed in target
// sections.
var (
	targetVariables        = []string{"probe", "title", "host", "alerts", "alertee", "interval", "routeinterval", "pace"}
	targetIgnoredVariables = []string{
		"menu", "remark", "hide", "note", "email", "slaves", "menuextra", "parents", "nomasterpoll", "rrdtool_host",
	}
	targetInheritedVariables = []string{"probe", "alerts", "alertee", "interval", "routeinterval", "pace"}
)

func (builder *configurationBuilder) buildTargets() {
	section, exists := builder.sections["Targets"]
	if !exists {
		startOfFirstFile := Position{File: builder.raw.files[0], Line: 1}
		builder.fail(startOfFirstFile, "the section *** Targets *** is missing. Add this section with the hosts that Deriba should measure")
		section = &rawNode{name: "Targets"}
	}
	root := &TargetSection{position: section.position}
	builder.buildTarget(root, section, nil)
	// A multihost target can refer to any other target, so its members are resolved after the whole tree is
	// built.
	for _, target := range builder.configuration.allTargets {
		builder.resolveMultihostMembers(target)
	}
	builder.warnAboutHostsWithSpaces()
	builder.checkDataFileNames()
	builder.resolvePaces()
	builder.warnAboutStep()
}

func (builder *configurationBuilder) warnAboutHostsWithSpaces() {
	for _, target := range builder.configuration.MeasuredTargets() {
		if !strings.ContainsAny(target.Host, " \t") {
			continue
		}
		position := target.effective["host"].position
		builder.warn(position, "Deriba cannot measure the target %s, because its host %q contains a space", target.Identifier, target.Host)
	}
}

// checkDataFileNames rejects identifiers that differ only in case. The data files are named after the
// identifiers, and the volume may be case-insensitive.
func (builder *configurationBuilder) checkDataFileNames() {
	firstByName := map[string]*TargetSection{}
	for _, target := range builder.configuration.MeasuredTargets() {
		name := strings.ToLower(target.Identifier)
		first, exists := firstByName[name]
		if exists {
			builder.fail(target.position, "the names of the targets %q and %q (at %v) differ only in capitalization, which many file systems ignore. "+
				"Rename one of the targets", target.Identifier, first.Identifier, first.position)
			continue
		}
		firstByName[name] = target
	}
}

// buildTarget fills in the target from its section and its parent, then builds the subsections. parent is nil
// for the root.
func (builder *configurationBuilder) buildTarget(target *TargetSection, section *rawNode, parent *TargetSection) {
	target.own = map[string]ResolvedValue{}
	target.effective = map[string]ResolvedValue{}
	target.parent = parent
	if parent != nil {
		target.Name = section.name
		target.position = section.position
		target.Identifier = section.name
		if parent.Identifier != "" {
			target.Identifier = parent.Identifier + "." + section.name
		}
		builder.configuration.allTargets = append(builder.configuration.allTargets, target)
	}
	builder.noRows(section, target.sectionName())
	builder.readTargetVariables(target, section)
	if parent == nil {
		builder.ignoreRootHost(target)
	}
	builder.resolveTargetValues(target)
	copyTargetFields(target)
	builder.resolveTargetAlerts(target)
	builder.resolveTargetAlertee(target)
	builder.checkTargetProbe(target, section)
	for _, subsection := range section.children {
		builder.buildTarget(&TargetSection{}, subsection, target)
	}
}

// readTargetVariables stores the variables written in the section and warns about ignored or unknown ones.
func (builder *configurationBuilder) readTargetVariables(target *TargetSection, section *rawNode) {
	for _, variable := range section.variables {
		switch variable.name {
		case "step", "pings":
			builder.warnAboutTargetStep(variable)
			continue
		case "hostinterval":
			builder.warnAboutHostInterval(variable)
			continue
		}
		isKnown := slices.Contains(targetVariables, variable.name) ||
			slices.Contains(builder.targetSettableSettings, variable.name)
		if !isKnown {
			builder.reportUnusedTargetVariable(target, variable)
			continue
		}
		previous, isSetTwice := target.own[variable.name]
		if isSetTwice {
			builder.warn(variable.position, "%s is already set in this section at %v. Deriba uses the later value, which is in this line",
				variable.name, previous.position)
		}
		if slices.Contains(paceVariables, variable.name) {
			builder.checkPaceVariable(variable)
		}
		target.own[variable.name] = setHere(builder.limitTimeout(variable))
	}
}

// reportUnusedTargetVariable distinguishes between ignored variables of SmokePing and unknown variables.
func (builder *configurationBuilder) reportUnusedTargetVariable(target *TargetSection, variable rawVariable) {
	if slices.Contains(targetIgnoredVariables, variable.name) {
		builder.warnOnce(variable, "Deriba ignores %q in all sections, because only SmokePing uses this setting", variable.name)
		return
	}
	knownNames := slices.Concat(targetVariables, builder.targetSettableSettings)
	builder.unknownVariable(variable, target.sectionName(), knownNames)
}

// ignoreRootHost removes a host written directly in *** Targets *** and warns about it. The root cannot be
// measured, because files and alerts are named after the identifier, which is empty for the root.
func (builder *configurationBuilder) ignoreRootHost(root *TargetSection) {
	host, hasHost := root.own["host"]
	if !hasHost {
		return
	}
	builder.warn(host.position, "Deriba ignores the host directly below *** Targets ***, because all targets require a section with a name. "+
		"Move the host below a line such as `+ Home`")
	delete(root.own, "host")
}

// resolveTargetValues combines the inherited values, the values of the section and the defaults of probe and
// title.
func (builder *configurationBuilder) resolveTargetValues(target *TargetSection) {
	if target.parent != nil {
		for name, value := range target.parent.effective {
			isInherited := slices.Contains(targetInheritedVariables, name) ||
				slices.Contains(builder.targetSettableSettings, name)
			if isInherited {
				target.effective[name] = value.asInheritedFrom(target.parent.displayName())
			}
		}
	}
	maps.Copy(target.effective, target.own)
	_, hasProbe := target.effective["probe"]
	if !hasProbe {
		target.effective["probe"] = defaultValue("ICMP", "the ICMP probe, because neither this section nor its parent sections set probe")
	}
	if target.parent == nil {
		return
	}
	_, hasTitle := target.effective["title"]
	if !hasTitle {
		target.effective["title"] = defaultValue(target.Name, "the name of the section")
	}
}

func copyTargetFields(target *TargetSection) {
	target.Host = target.effective["host"].Value
	target.ProbeName = target.effective["probe"].Value
	target.Title = target.effective["title"].Value
}

// resolveTargetAlerts stores the defined alerts in AlertNames without duplicates. The daemon checks each
// entry once per minute, so a duplicate would cause a second notification. Unknown and repeated names are
// reported only for the section that contains them, not for sections that inherit them.
func (builder *configurationBuilder) resolveTargetAlerts(target *TargetSection) {
	alertsValue, hasAlerts := target.effective["alerts"]
	if !hasAlerts {
		return
	}
	alerts := builder.configuration.Alerts
	var repeatedNames []string
	for _, alertName := range strings.FieldsFunc(alertsValue.Value, isAlertNameSeparator) {
		_, isDefined := alerts.Definitions[alertName]
		switch {
		case isDefined && slices.Contains(target.AlertNames, alertName):
			if !slices.Contains(repeatedNames, alertName) {
				repeatedNames = append(repeatedNames, alertName)
			}
		case isDefined:
			target.AlertNames = append(target.AlertNames, alertName)
		case alertsValue.origin == OriginKindSetHere && !builder.invalidAlerts[alertName]:
			builder.fail(alertsValue.position, "the alert %q is not defined in *** Alerts ***%s", alertName, suggest.DidYouMean(alertName, alerts.Order))
		}
	}
	if alertsValue.origin != OriginKindSetHere {
		return
	}
	for _, alertName := range repeatedNames {
		builder.warn(alertsValue.position, "the alert %q appears more than once in alerts. Deriba evaluates it only once per minute", alertName)
	}
}

func isAlertNameSeparator(character rune) bool {
	return character == ',' || character == ' ' || character == '\t'
}

func (builder *configurationBuilder) resolveTargetAlertee(target *TargetSection) {
	ownAlertee, writesAlertee := target.own["alertee"]
	if writesAlertee {
		// Problems are reported only for the section that contains the alertee, not for sections that inherit it.
		recipients, err := parseRecipients(ownAlertee.Value)
		if err != nil {
			builder.fail(ownAlertee.position, "alertee = %q: %v", ownAlertee.Value, err)
		}
		builder.checkRecipientPrograms(recipients, ownAlertee.position)
	}
	alertee, hasAlertee := target.effective["alertee"]
	if hasAlertee {
		// An invalid value has already been reported above or for the parent section that contains it.
		target.AdditionalRecipients, _ = parseRecipients(alertee.Value)
	}
}

// checkTargetProbe checks the probe of a target and the probe settings in its section.
func (builder *configurationBuilder) checkTargetProbe(target *TargetSection, section *rawNode) {
	ownProbe, writesProbe := target.own["probe"]
	if writesProbe {
		// Groups are checked as well, in order to find typos.
		builder.probeForTarget(ownProbe.Value, ownProbe.position)
	}
	if !target.IsMeasured() {
		return
	}
	// The default probe does not have a position, so problems refer to the target section.
	probePosition := target.effective["probe"].position
	if probePosition.File == "" {
		probePosition = target.position
	}
	instance, found := builder.probeForTarget(target.ProbeName, probePosition)
	if !found {
		return
	}
	builder.warnAboutSettingsWithoutEffect(target, section, instance)
	builder.warnAboutRouteInterval(target.own, instance.Type)
}

// warnAboutSettingsWithoutEffect warns about probe settings in the section that the probe type does not have
// or allows only in the probe section. If a setting is written twice, it warns about the later one, which
// takes effect.
func (builder *configurationBuilder) warnAboutSettingsWithoutEffect(target *TargetSection, section *rawNode, instance *ProbeInstance) {
	acceptedSettings := targetSettableProbeSettings(instance.Type)
	for _, variable := range section.variables {
		isProbeSetting := slices.Contains(builder.targetSettableSettings, variable.name) &&
			!slices.Contains(targetVariables, variable.name)
		if !isProbeSetting || slices.Contains(acceptedSettings, variable.name) {
			continue
		}
		isWinningValue := target.own[variable.name].position == variable.position
		if !isWinningValue {
			continue
		}
		if slices.Contains(probeSettingNames(instance.Type), variable.name) {
			builder.warn(variable.position, "Deriba ignores %s in the section of the target %s. Write this setting in *** Probes ***, below the probe %s",
				variable.name, target.Identifier, instance.name)
			continue
		}
		builder.warn(variable.position, "Deriba ignores %s for the target %s, because %s probes do not have this setting",
			variable.name, target.Identifier, instance.Type)
	}
}

// resolveMultihostMembers converts a host such as "/Internet/Google /Internet/Cloudflare" to target
// identifiers. In SmokePing, /Internet/Google~slave1 refers to the measurements of a slave. Deriba does not
// have slaves and ignores such members with a warning.
func (builder *configurationBuilder) resolveMultihostMembers(target *TargetSection) {
	if !strings.HasPrefix(target.Host, "/") {
		return
	}
	hostValue := target.effective["host"]
	for member := range strings.FieldsSeq(target.Host) {
		if strings.Contains(member, "~") {
			builder.warn(hostValue.position, "Deriba ignores the multihost member %q, because it refers to measurements of another computer", member)
			continue
		}
		identifier := strings.ReplaceAll(strings.Trim(member, "/"), "/", ".")
		if !builder.isMeasuredTarget(identifier) {
			builder.fail(hostValue.position, "the multihost member %q is not the path of a measured target, such as /Internet/Cloudflare", member)
			continue
		}
		target.multihostMembers = append(target.multihostMembers, identifier)
	}
}

func (builder *configurationBuilder) isMeasuredTarget(identifier string) bool {
	for _, candidate := range builder.configuration.allTargets {
		if candidate.Identifier == identifier && candidate.IsMeasured() {
			return true
		}
	}
	return false
}

// sectionName returns the section name for messages, such as "Targets" or "Targets Internet.Quad9".
func (target *TargetSection) sectionName() string {
	if target.Identifier == "" {
		return "Targets"
	}
	return "Targets " + target.Identifier
}

// displayName returns the identifier, or "*** Targets ***" for the root.
func (target *TargetSection) displayName() string {
	if target.Identifier == "" {
		return "*** Targets ***"
	}
	return target.Identifier
}

// targetSettableProbeSettings returns the settings of a probe type that are allowed in target sections.
func targetSettableProbeSettings(typeName string) []string {
	var names []string
	for _, setting := range probe.DescribeKnownType(typeName).Settings {
		if setting.SettableOnTarget {
			names = append(names, setting.Name)
		}
	}
	return names
}

func allTargetSettableProbeSettings() []string {
	var names []string
	for _, typeName := range probe.TypeNames() {
		for _, settingName := range targetSettableProbeSettings(typeName) {
			if !slices.Contains(names, settingName) {
				names = append(names, settingName)
			}
		}
	}
	slices.Sort(names)
	return names
}
