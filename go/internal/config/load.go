// Package config loads SmokePing configuration files. The language and the
// meaning of the sections are the same as in SmokePing. Therefore, users can
// load existing files without changes.
//
// # Differences from SmokePing
//
//   - All sections except *** Targets *** are optional. Values that are not
//     written have defaults, such as the ICMP probe.
//   - Targets are measured at an interval instead of in steps. The step and
//     the pings of an existing file determine the interval of its probes
//     (see scheduling.go).
//   - Syntax errors and errors in @include lines are reported together.
//     All other errors are reported together once these are fixed. Each
//     error has its file:line. The errors of an undeclared probe contain
//     the name of the probe instead, unless they concern a target. Errors
//     about misspelled names contain a "did you mean" suggestion.
//   - Each effective value of a target is stored with its origin.
//     `deriba config explain` prints where the value is set or that it is a
//     default.
package config

// parseRaw first reads the text into a tree of sections. configurationBuilder then converts the tree to a
// Configuration.

import (
	"fmt"
	"slices"
	"strings"

	"deriba/internal/suggest"
)

func Load(path string, options LoadOptions) (*Configuration, error) {
	options = options.withDefaults()
	content, err := options.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the configuration: %w", err)
	}
	return Parse(path, content, options)
}

// Parse reads and validates configuration text. The name appears as the file name in positions, and relative
// @include paths are resolved from its directory.
func Parse(name string, content []byte, options LoadOptions) (*Configuration, error) {
	options = options.withDefaults()
	raw, err := parseRaw(name, content, options.ReadFile)
	if err != nil {
		return nil, err
	}
	// The order matters. Probes inherit step and pings from *** Database ***, and targets refer to probes and
	// alerts by name.
	builder := newConfigurationBuilder(options, raw)
	builder.buildGeneral()
	builder.buildDatabase()
	builder.noteIgnoredSection("Presentation", "Deriba ignores the section Presentation with the settings for the web pages of SmokePing")
	builder.buildProbes()
	builder.buildAlerts()
	builder.noteIgnoredSection("Slaves", "Deriba measures the targets only from this computer and ignores the section Slaves")
	builder.noteIgnoredSection("InfluxDB", "Deriba cannot send the measurements to InfluxDB and ignores the section InfluxDB")
	builder.buildTargets()
	builder.checkSendmailProgram()
	builder.validateProbes()
	if len(builder.errors) > 0 {
		return nil, &Error{Errors: builder.errors, Warnings: builder.warnings}
	}
	builder.configuration.Warnings = builder.warnings
	return builder.configuration, nil
}

// configurationBuilder converts the raw tree to a Configuration. It collects all errors instead of stopping
// at the first one.
type configurationBuilder struct {
	options LoadOptions
	raw     *rawConfiguration
	// sections contains the top-level sections by name.
	sections      map[string]*rawNode
	configuration *Configuration
	errors        []Diagnostic
	warnings      []Diagnostic
	// targetSettableSettings are the settings of all probe types that are allowed in target sections. Targets
	// inherit them, regardless of the type of their probe.
	targetSettableSettings []string
	// probesWithSubprobes lists the subprobes of each probe section that has any. Targets must use a subprobe
	// instead of such a section.
	probesWithSubprobes map[string][]string
	// reportedProbeNames prevents an error for each target that inherits an invalid probe name.
	reportedProbeNames map[string]bool
	// invalidAlerts contains the names of the alert sections that do not have a definition because of an error.
	invalidAlerts map[string]bool
	// reportedVariables contains the variables about which warnOnce has already warned.
	reportedVariables map[string]bool
	databaseStep      smokePingStep
	// firstStepPosition is the position of the first step or pings variable, or nil if the file contains
	// neither.
	firstStepPosition *Position
	// firstEmailRecipientPosition is the position of the first recipient list with an email address, or nil.
	firstEmailRecipientPosition *Position
}

func newConfigurationBuilder(options LoadOptions, raw *rawConfiguration) *configurationBuilder {
	sections := map[string]*rawNode{}
	for _, section := range raw.sections {
		sections[section.name] = section
	}
	configuration := &Configuration{Probes: map[string]*ProbeInstance{}}
	return &configurationBuilder{
		options:                options,
		raw:                    raw,
		sections:               sections,
		configuration:          configuration,
		targetSettableSettings: allTargetSettableProbeSettings(),
		databaseStep:           defaultStep,
		probesWithSubprobes:    map[string][]string{},
		reportedProbeNames:     map[string]bool{},
		invalidAlerts:          map[string]bool{},
		reportedVariables:      map[string]bool{},
	}
}

// fail records an error. It records the error about a setting only once, although several subprobes can
// inherit the setting.
func (builder *configurationBuilder) fail(position Position, format string, arguments ...any) {
	diagnostic := newDiagnostic(position, format, arguments...)
	if !slices.Contains(builder.errors, diagnostic) {
		builder.errors = append(builder.errors, diagnostic)
	}
}

func (builder *configurationBuilder) warn(position Position, format string, arguments ...any) {
	builder.warnings = append(builder.warnings, newDiagnostic(position, format, arguments...))
}

// warnOnce warns about the first use of a variable and ignores all further uses.
func (builder *configurationBuilder) warnOnce(variable rawVariable, format string, arguments ...any) {
	if builder.reportedVariables[variable.name] {
		return
	}
	builder.reportedVariables[variable.name] = true
	builder.warn(variable.position, format, arguments...)
}

// unknownVariable records a warning, or an error if LoadOptions.Strict is set.
func (builder *configurationBuilder) unknownVariable(variable rawVariable, sectionName string, knownNames []string) {
	suggestion := suggest.DidYouMean(variable.name, knownNames)
	message := fmt.Sprintf("unknown setting %q in the section %s%s", variable.name, sectionName, suggestion)
	if builder.options.Strict {
		builder.fail(variable.position, "%s", message)
		return
	}
	builder.warn(variable.position, "%s. Deriba ignores this line", message)
}

// noRows records an error for each table row in a section that does not allow tables.
func (builder *configurationBuilder) noRows(node *rawNode, sectionName string) {
	for _, row := range node.rows {
		builder.fail(row.position, "the line %q in the section %s is neither a setting, such as `name = value`, nor the start of a subsection, "+
			"such as `+ Name`", strings.Join(row.cells, " "), sectionName)
	}
}

func (builder *configurationBuilder) noSubsections(node *rawNode, sectionName string) {
	for _, child := range node.children {
		builder.fail(child.position, "the section %s cannot have subsections. Remove the subsection %q, or move it to another section",
			sectionName, child.name)
	}
}

func (builder *configurationBuilder) noteIgnoredSection(sectionName string, why string) {
	section, exists := builder.sections[sectionName]
	if !exists {
		return
	}
	builder.warn(section.position, "%s", why)
}

// readYesOrNo accepts the same words as the yes-or-no settings of the probes. For other words, it records an
// error and returns false.
func (builder *configurationBuilder) readYesOrNo(variable rawVariable) bool {
	switch strings.ToLower(variable.value) {
	case "yes", "true", "on", "1":
		return true
	case "no", "false", "off", "0":
		return false
	}
	builder.fail(variable.position, "%s = %q is not valid. Write yes or no", variable.name, variable.value)
	return false
}
