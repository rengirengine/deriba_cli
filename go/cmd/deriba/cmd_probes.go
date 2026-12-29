package main

import (
	"fmt"

	"deriba/internal/config"
	"deriba/internal/probe"
	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

const probesUsage = `usage: deriba probes [TYPE]

Probes are the methods with which Deriba measures servers and routers. Deriba
lists their types or, if you enter one TYPE in uppercase or lowercase letters,
the settings of this type with their default values.

To select a probe for a server or router, write "probe = TYPE" in its section of
the configuration file. You can also define a probe with your own settings in
the section *** Probes ***.`

func runProbes(invocation *invocation, arguments []string) int {
	if len(arguments) > 1 {
		return printUsageProblem(invocation, probesUsage, newUsageProblem("probes accepts at most one TYPE. Remove %s", quotedArguments(arguments[1:])))
	}
	if len(arguments) == 0 {
		printProbeTypes(invocation)
		return exitSuccess
	}
	typeName, problem := parseProbeTypeName(arguments[0])
	if problem != nil {
		return printUsageProblem(invocation, probesUsage, problem)
	}
	printProbeType(invocation, probe.DescribeKnownType(typeName))
	return exitSuccess
}

// parseProbeTypeName ignores the difference between uppercase and lowercase letters. It returns the official
// spelling, such as "TCPPing" for "tcpping".
func parseProbeTypeName(name string) (string, *usageProblem) {
	typeName, known := probe.CanonicalTypeNameIgnoringCase(name)
	if !known {
		suggestion := suggest.DidYouMean(name, probe.TypeNames())
		return "", newUsageProblem("unknown probe type %q%s. Run `deriba probes` to see the names of all types", name, suggestion)
	}
	return typeName, nil
}

func printProbeTypes(invocation *invocation) {
	fmt.Fprint(invocation.stdout, "To select one of these probes, write \"probe = TYPE\" in the section of a target.\n\n")
	for _, typeName := range probe.TypeNames() {
		summaryLines := textfmt.Wrap(probe.DescribeKnownType(typeName).Summary, 64)
		for lineIndex, summaryLine := range summaryLines {
			label := ""
			if lineIndex == 0 {
				label = typeName
			}
			fmt.Fprintf(invocation.stdout, "  %-11s %s\n", label, summaryLine)
		}
	}
	fmt.Fprintln(invocation.stdout)
	printWrapped(invocation, "Run `deriba probes TYPE` to see the settings of a type and their default values. "+
		"You can define a probe with your own settings in the section *** Probes *** of the configuration file.")
}

func printProbeType(invocation *invocation, description probe.TypeDescription) {
	printWrapped(invocation, description.Type+": "+description.Summary)
	fmt.Fprintln(invocation.stdout, "\nSettings of the probe:")
	printProbeSettings(invocation, description.Settings)
	fmt.Fprintln(invocation.stdout, "\nSettings for the time between the pings:")
	printProbeSettings(invocation, config.PaceSettings(description.Type))
	fmt.Fprintln(invocation.stdout)
	printWrapped(invocation, "Write the settings for a probe in its section below *** Probes ***, "+
		"and the settings for a target in its section below *** Targets ***.")
}

func printProbeSettings(invocation *invocation, settings []probe.SettingDescription) {
	for _, setting := range settings {
		fmt.Fprintf(invocation.stdout, "  %-16s %s, %s\n", setting.Name, whereSettingIsSet(setting), describeSettingDefault(setting))
		for _, meaningLine := range textfmt.Wrap(setting.Meaning, 58) {
			fmt.Fprintf(invocation.stdout, "  %-16s   %s\n", "", meaningLine)
		}
	}
}

func whereSettingIsSet(setting probe.SettingDescription) string {
	if setting.SettableOnTarget {
		return "for the probe or a target"
	}
	return "only for the probe"
}

func describeSettingDefault(setting probe.SettingDescription) string {
	if setting.DefaultValue != "" {
		return "default " + textfmt.ValueWithUnit(setting.DefaultValue, setting.Unit)
	}
	if setting.Unit != "" {
		return "in " + setting.Unit + ", without a default value"
	}
	return "without a default value"
}
