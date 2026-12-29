package main

// This file parses the command line, prints usage problems and loads the configuration for most commands.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

// newFlagSet returns a flag set that does not print anything. parseFlags converts its errors into usage
// problems, which printUsageProblem prints.
func newFlagSet(commandName string) *flag.FlagSet {
	flagSet := flag.NewFlagSet(strings.TrimSpace("deriba "+commandName), flag.ContinueOnError)
	flagSet.SetOutput(io.Discard)
	flagSet.Usage = func() {}
	return flagSet
}

// usageProblem is a mistake on the command line. helpRequested is true if --help appears among other flags.
// This is not a mistake, so printUsageProblem prints only the usage.
type usageProblem struct {
	firstLine     string
	helpRequested bool
}

// newUsageProblem adds the prefix "deriba: " to the message.
func newUsageProblem(format string, arguments ...any) *usageProblem {
	return &usageProblem{firstLine: "deriba: " + fmt.Sprintf(format, arguments...)}
}

// printUsageProblem prints the problem, the synopsis and the command for the complete usage to standard
// error. The complete usage would scroll the problem off the screen. For a request for help, it prints the
// complete usage to standard output and returns exitSuccess.
func printUsageProblem(invocation *invocation, usage string, problem *usageProblem) int {
	if problem.helpRequested {
		fmt.Fprintln(invocation.stdout, usage)
		return exitSuccess
	}
	synopsis := usageSynopsis(usage)
	helpCommand := "deriba --json --help"
	if name := usageCommandName(synopsis); name != "" {
		helpCommand = "deriba help " + name
	}
	fmt.Fprintf(invocation.stderr, "%s\n%s\nRun `%s` to see all options.\n", problem.firstLine, synopsis, helpCommand)
	return exitUsage
}

// printSubcommandProblem prints the problem and the complete usage of the parent command, because this usage
// is short and lists the subcommands.
func printSubcommandProblem(invocation *invocation, parentUsage string, problem *usageProblem) int {
	fmt.Fprintf(invocation.stderr, "%s\n\n%s\n", problem.firstLine, parentUsage)
	return exitUsage
}

// usageSynopsis returns the first paragraph of a usage, which contains the lines with "usage:".
func usageSynopsis(usage string) string {
	synopsis, _, _ := strings.Cut(usage, "\n\n")
	return synopsis
}

// usageCommandName returns the command in a synopsis, such as "config check" for "usage: deriba config check
// [--config FILE]". The command ends before the first word that contains characters other than lowercase
// letters and dashes.
func usageCommandName(synopsis string) string {
	firstLine, _, _ := strings.Cut(synopsis, "\n")
	fields := strings.Fields(firstLine)
	var names []string
	for index := 2; index < len(fields); index++ {
		if !commandWordPattern.MatchString(fields[index]) {
			break
		}
		names = append(names, fields[index])
	}
	return strings.Join(names, " ")
}

var commandWordPattern = regexp.MustCompile(`^[a-z][a-z-]*$`)

// choiceProblem returns the problem of an option with an invalid value and suggests the most similar choice.
func choiceProblem(optionName string, value string, choices []string) *usageProblem {
	return newUsageProblem("the value of %s must be %s%s", optionName, textfmt.JoinWithConjunction(choices, "or"), suggest.DidYouMean(value, choices))
}

// targetCountProblem returns the problem of a command that requires exactly one TARGET. It lists the measured
// targets if the configuration can be read.
func targetCountProblem(invocation *invocation, commandName string, configurationPath string) *usageProblem {
	configuration, err := loadConfiguration(invocation, configurationPath)
	if err != nil {
		return newUsageProblem("%s requires the name of exactly one target", commandName)
	}
	return newUsageProblem("%s requires the name of exactly one target (%s)", commandName, configuration.DescribeMeasuredTargets())
}

// findHostProblem returns nil if there is at least one HOST and none is empty. A shell passes an empty HOST
// for a quoted variable that is not set.
func findHostProblem(commandName string, hosts []string) *usageProblem {
	if len(hosts) == 0 {
		return newUsageProblem("%s requires at least one HOST", commandName)
	}
	for _, host := range hosts {
		if strings.TrimSpace(host) == "" {
			return newUsageProblem("HOST must not be empty. Enter a host name or an IP address")
		}
	}
	return nil
}

func durationOfSeconds(seconds float64) time.Duration {
	return time.Duration(math.Round(seconds * float64(time.Second)))
}

// parseFlags parses the flags and returns the positional arguments. Unlike flag.FlagSet.Parse, it also
// accepts flags after positional arguments, as in `deriba show Cloudflare --last 1h`. All arguments after
// "--" are positional.
func parseFlags(flagSet *flag.FlagSet, arguments []string) ([]string, *usageProblem) {
	flagArguments, argumentsAfterDoubleDash := splitAtDoubleDash(arguments)
	var positionals []string
	remaining := flagArguments
	for {
		err := flagSet.Parse(remaining)
		if errors.Is(err, flag.ErrHelp) {
			return nil, &usageProblem{firstLine: flagSet.Name() + ": help requested", helpRequested: true}
		}
		if err != nil {
			return nil, &usageProblem{firstLine: flagSet.Name() + ": " + describeFlagError(flagSet, err)}
		}
		if flagSet.NArg() == 0 {
			break
		}
		positionals = append(positionals, flagSet.Arg(0))
		remaining = flagSet.Args()[1:]
	}
	return append(positionals, argumentsAfterDoubleDash...), nil
}

// parseFlagsWithoutArguments returns a usage problem if there are positional arguments.
func parseFlagsWithoutArguments(flagSet *flag.FlagSet, arguments []string) *usageProblem {
	positionals, problem := parseFlags(flagSet, arguments)
	if problem == nil && len(positionals) > 0 {
		commandName := strings.TrimPrefix(flagSet.Name(), "deriba ")
		problem = newUsageProblem("%s does not take positional arguments. Remove %s", commandName, quotedArguments(positionals))
	}
	return problem
}

// optionIsGiven returns true if the command line contains at least one of the options.
func optionIsGiven(flagSet *flag.FlagSet, optionNames ...string) bool {
	isGiven := false
	flagSet.Visit(func(givenFlag *flag.Flag) {
		isGiven = isGiven || slices.Contains(optionNames, givenFlag.Name)
	})
	return isGiven
}

// quotedArguments quotes each argument, so that empty strings and spaces are visible.
func quotedArguments(arguments []string) string {
	var quoted []string
	for _, argument := range arguments {
		quoted = append(quoted, strconv.Quote(argument))
	}
	return textfmt.JoinWithConjunction(quoted, "and")
}

// These patterns match the errors of the flag package, which write options with a single dash.
var (
	undefinedFlagPattern  = regexp.MustCompile(`^flag provided but not defined: -+(.*)$`)
	missingValuePattern   = regexp.MustCompile(`^flag needs an argument: -+(.*)$`)
	invalidValuePattern   = regexp.MustCompile(`^invalid (?:boolean )?value (".*") for (?:flag )?-+([^:]*): .*$`)
	invalidSyntaxFlagText = "bad flag syntax: "
)

// describeFlagError converts an error of the flag package into the style of Deriba, with two dashes, and
// suggests an option for a misspelled one.
func describeFlagError(flagSet *flag.FlagSet, err error) string {
	message := err.Error()
	if match := undefinedFlagPattern.FindStringSubmatch(message); match != nil {
		var optionNames []string
		flagSet.VisitAll(func(definedFlag *flag.Flag) {
			optionNames = append(optionNames, "--"+definedFlag.Name)
		})
		return "unknown option --" + match[1] + suggest.DidYouMean("--"+match[1], optionNames)
	}
	if match := missingValuePattern.FindStringSubmatch(message); match != nil {
		return "--" + match[1] + " requires a value"
	}
	if match := invalidValuePattern.FindStringSubmatch(message); match != nil {
		description := fmt.Sprintf("%s is not a valid value for --%s", match[1], match[2])
		if expected := describeExpectedValue(flagSet.Lookup(match[2])); expected != "" {
			description += ". Use " + expected
		}
		return description
	}
	if option, isInvalidSyntax := strings.CutPrefix(message, invalidSyntaxFlagText); isInvalidSyntax {
		return "the option " + strconv.Quote(option) + " has an invalid form. Options begin with two dashes, as in --help"
	}
	return message
}

// describeExpectedValue returns the type of value that a flag requires, such as "a whole number", or an empty
// string if it is unknown.
func describeExpectedValue(definedFlag *flag.Flag) string {
	if definedFlag == nil {
		return ""
	}
	getter, ok := definedFlag.Value.(flag.Getter)
	if !ok {
		return ""
	}
	switch getter.Get().(type) {
	case int, int64, uint, uint64:
		return "a whole number"
	case float64:
		return "a number"
	case bool:
		return "true or false"
	}
	return ""
}

// splitAtDoubleDash returns the arguments before and after the first "--".
func splitAtDoubleDash(arguments []string) ([]string, []string) {
	for index, argument := range arguments {
		if argument == "--" {
			return arguments[:index], arguments[index+1:]
		}
	}
	return arguments, nil
}

// stringList is a flag that can be repeated.
type stringList []string

func (list *stringList) String() string {
	return strings.Join(*list, ",")
}

func (list *stringList) Set(value string) error {
	*list = append(*list, value)
	return nil
}

func addConfigurationFlag(invocation *invocation, flagSet *flag.FlagSet) *string {
	return flagSet.String("config", invocation.paths.ConfigurationFile.Path, "")
}

// loadConfiguration reads the configuration file. If it does not exist, the error recommends `deriba config
// init`.
func loadConfiguration(invocation *invocation, path string) (*config.Configuration, error) {
	options := config.LoadOptions{DefaultDataDirectory: invocation.paths.DataDirectory.Path}
	configuration, err := config.Load(path, options)
	if errors.Is(err, os.ErrNotExist) {
		return nil, newMissingConfiguration(invocation, path)
	}
	return configuration, err
}

// missingConfiguration is the error of loadConfiguration for a file that does not exist. Most commands print
// it with the prefix "deriba: ", in contrast to errors in a configuration.
type missingConfiguration struct {
	path          string
	isDefaultPath bool // true if path is the location that Deriba uses without --config
}

func newMissingConfiguration(invocation *invocation, path string) *missingConfiguration {
	return &missingConfiguration{path: path, isDefaultPath: path == invocation.paths.ConfigurationFile.Path}
}

func (missing *missingConfiguration) Error() string {
	if missing.isDefaultPath {
		return fmt.Sprintf("the configuration file %s does not exist. Run `deriba config init` to create it, or select another file with --config FILE", missing.path)
	}
	return fmt.Sprintf("the configuration file %s does not exist. Run `deriba config init --config %q` to create it",
		missing.path, missing.path)
}
