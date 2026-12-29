package main

// `deriba completion SHELL` prints a script for bash, zsh or fish that completes commands, options and
// targets.

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"deriba/internal/probe"
)

const completionUsage = `usage: deriba completion bash|zsh|fish
       deriba completion targets [--config FILE]

Let your shell complete the commands, options, probe types and targets of Deriba
when you press the Tab key. For the current session, run the command for your
shell:
  bash:  eval "$(deriba completion bash)"
  zsh:   eval "$(deriba completion zsh)"
  fish:  deriba completion fish | source

For all future sessions, add the same command to ~/.bashrc or ~/.zshrc. In fish,
save the output of ` + "`deriba completion fish`" + ` to the file
~/.config/fish/completions/deriba.fish.

The scripts for the shells run ` + "`deriba completion targets`" + `, which reads the
targets from your configuration file.`

var completionShells = []string{"bash", "zsh", "fish"}

func runCompletion(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 && arguments[0] == "targets" {
		return runCompletionTargets(invocation, arguments[1:])
	}
	positionals, problem := parseFlags(newFlagSet("completion"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, completionUsage, problem)
	}
	if len(positionals) != 1 {
		return printUsageProblem(invocation, completionUsage, newUsageProblem("completion requires the name of your shell, which can be bash, zsh or fish"))
	}
	completion := newCompletionData(allCommands())
	switch positionals[0] {
	case "bash":
		fmt.Fprint(invocation.stdout, bashCompletionScript(completion))
	case "zsh":
		fmt.Fprint(invocation.stdout, zshCompletionScript(completion))
	case "fish":
		fmt.Fprint(invocation.stdout, fishCompletionScript(completion))
	default:
		return printUsageProblem(invocation, completionUsage, choiceProblem("SHELL", positionals[0], completionShells))
	}
	return exitSuccess
}

// runCompletionTargets prints the identifiers of the measured targets for the completion scripts, one per
// line.
func runCompletionTargets(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("completion targets")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, completionUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, *configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	for _, target := range configuration.MeasuredTargets() {
		fmt.Fprintln(invocation.stdout, target.Identifier)
	}
	return exitSuccess
}

// completionCommand describes one command for the completion scripts.
type completionCommand struct {
	name        string
	summary     string
	subcommands []string
	// options contains the names of the options without the leading "--".
	options []string
	// optionsWithValues contains the options that require a value, such as last.
	optionsWithValues []string
	// argument has the same meaning as in command.
	argument string
}

type completionData struct {
	commands   []completionCommand
	probeTypes []string
	// optionChoices contains the possible values of the options. The format is that of argument in command.
	optionChoices map[string]string
}

type usageOption struct {
	name string
	// value is the placeholder of the value, such as FILE, or its choices, such as loss|rtt. It is empty if the
	// option does not have a value.
	value string
}

// usageOptionPattern matches the entries in the option lists of the usage texts, such as "  --last SPAN" and
// "  --json". The second group is the placeholder of the value.
var usageOptionPattern = regexp.MustCompile(`(?m)^ {2,}--([a-z][a-z-]*)(?: ([A-Z][A-Z=_]*))?`)

// synopsisOptionPattern matches the options in the synopsis of a usage text, such as "[--config FILE]",
// "[--type loss|rtt]" and "[--strict]".
var synopsisOptionPattern = regexp.MustCompile(`--([a-z][a-z-]*)( [A-Z][A-Z:=_]*| [a-z0-9]+(?:\|[a-z0-9]+)+)?`)

// usageOptions returns the options in the synopsis and in the option list of a usage text. An option can
// occur twice.
func usageOptions(usage string) []usageOption {
	var options []usageOption
	synopsis, _, _ := strings.Cut(usage, "\n\n")
	for _, match := range synopsisOptionPattern.FindAllStringSubmatch(synopsis, -1) {
		options = append(options, usageOption{name: match[1], value: strings.TrimSpace(match[2])})
	}
	for _, match := range usageOptionPattern.FindAllStringSubmatch(usage, -1) {
		options = append(options, usageOption{name: match[1], value: match[2]})
	}
	return options
}

// optionChoicesOutsideSynopsis contains the values of options whose choices are not listed in a synopsis.
// Choices such as "--type loss|rtt" are read from the synopsis.
var optionChoicesOutsideSynopsis = map[string]string{
	"config": "files",
	"folder": "files",
	"output": "files",
	"target": "targets",
	"probe":  "probe-types",
	"sort":   strings.Join(reportSortOrderNames, " "),
	"color":  strings.Join(colorModeNames, " "),
	"kind":   strings.Join(eventKinds, " "),
}

// newCompletionData collects the commands that `deriba help` lists, their subcommands and the options in
// their usage texts. It assumes that an option has the same choices in all commands.
func newCompletionData(commands []command) completionData {
	completion := completionData{
		probeTypes:    probe.TypeNames(),
		optionChoices: maps.Clone(optionChoicesOutsideSynopsis),
	}
	for _, command := range commands {
		if command.hidden {
			continue
		}
		completionCommand := completionCommand{
			name:     command.name,
			summary:  command.summary,
			argument: command.argument,
		}
		usages := []string{command.usage}
		for _, subcommand := range command.subcommands {
			if subcommand.hidden {
				continue
			}
			completionCommand.subcommands = append(completionCommand.subcommands, subcommand.name)
			usages = append(usages, subcommand.usage)
		}
		for _, usage := range usages {
			for _, option := range usageOptions(usage) {
				if slices.Contains(completionCommand.options, option.name) {
					continue
				}
				completionCommand.options = append(completionCommand.options, option.name)
				if option.value != "" {
					completionCommand.optionsWithValues = append(completionCommand.optionsWithValues, option.name)
				}
				if strings.Contains(option.value, "|") {
					completion.optionChoices[option.name] = strings.ReplaceAll(option.value, "|", " ")
				}
			}
		}
		completionCommand.options = append(completionCommand.options, "help")
		completion.commands = append(completion.commands, completionCommand)
	}
	return completion
}

// commandNames returns the names, separated by spaces.
func (completion completionData) commandNames() string {
	var names []string
	for _, command := range completion.commands {
		names = append(names, command.name)
	}
	return strings.Join(names, " ")
}

func bashCompletionScript(completion completionData) string {
	var script strings.Builder
	script.WriteString(`# bash completion for Deriba, written by deriba completion bash.
# Load it with: eval "$(deriba completion bash)"

_deriba_targets() {
    local configuration="" index
    for ((index = 1; index < COMP_CWORD; index++)); do
        if [[ ${COMP_WORDS[index]} == --config ]]; then
            configuration=${COMP_WORDS[index + 1]}
            # The shell replaces a tilde only after the user has entered the command.
            configuration=${configuration/#\~\//$HOME/}
        fi
    done
    if [[ -n $configuration ]]; then
        deriba completion targets --config "$configuration" 2>/dev/null
    else
        deriba completion targets 2>/dev/null
    fi
}

_deriba_complete_value() {
    local choices=$1 current=$2
    case $choices in
        # The shell completes the paths itself, because it escapes spaces and adds a slash to directories.
        files) COMPREPLY=() ;;
        targets) COMPREPLY=($(compgen -W "$(_deriba_targets)" -- "$current")) ;;
        probe-types) COMPREPLY=($(compgen -W "`)
	script.WriteString(strings.Join(completion.probeTypes, " "))
	script.WriteString(`" -- "$current")) ;;
        commands) COMPREPLY=($(compgen -W "`)
	script.WriteString(completion.commandNames())
	script.WriteString(`" -- "$current")) ;;
        *) COMPREPLY=($(compgen -W "$choices" -- "$current")) ;;
    esac
}

_deriba() {
    local current=${COMP_WORDS[COMP_CWORD]}
    local previous=${COMP_WORDS[COMP_CWORD - 1]}
    local command=${COMP_WORDS[1]}
    COMPREPLY=()
    if ((COMP_CWORD == 1)); then
        _deriba_complete_value commands "$current"
        return
    fi
    local options="" options_with_values="" subcommands="" argument=""
    case $command in
`)
	for _, command := range completion.commands {
		fmt.Fprintf(&script, "        %s)\n", command.name)
		fmt.Fprintf(&script, "            options=%q\n", "--"+strings.Join(command.options, " --"))
		fmt.Fprintf(&script, "            options_with_values=%q\n", " "+strings.Join(command.optionsWithValues, " ")+" ")
		if len(command.subcommands) > 0 {
			fmt.Fprintf(&script, "            subcommands=%q\n", strings.Join(command.subcommands, " "))
		}
		if command.argument != "" {
			fmt.Fprintf(&script, "            argument=%q\n", command.argument)
		}
		script.WriteString("            ;;\n")
	}
	script.WriteString(`        *) return ;;
    esac
    if [[ $previous == --* && $options_with_values == *" ${previous#--} "* ]]; then
        case ${previous#--} in
`)
	for _, optionName := range slices.Sorted(maps.Keys(completion.optionChoices)) {
		fmt.Fprintf(&script, "            %s) _deriba_complete_value %q \"$current\" ;;\n", optionName, completion.optionChoices[optionName])
	}
	script.WriteString(`        esac
        return
    fi
    if [[ $current == -* ]]; then
        COMPREPLY=($(compgen -W "$options" -- "$current"))
        return
    fi
    if [[ -n $subcommands ]] && ((COMP_CWORD == 2)); then
        COMPREPLY=($(compgen -W "$subcommands" -- "$current"))
        return
    fi
    if [[ -n $argument ]]; then
        _deriba_complete_value "$argument" "$current"
    fi
}

complete -o default -F _deriba deriba
`)
	return script.String()
}

// zshCompletionScript returns the bash script with a header that loads bashcompinit. This function of zsh
// runs completion scripts for bash.
func zshCompletionScript(completion completionData) string {
	return `# zsh completion for Deriba, written by deriba completion zsh.
# Load it with: eval "$(deriba completion zsh)"
# It uses the bash completion through bashcompinit, which zsh includes.

if (( ! $+functions[compdef] )); then
    autoload -U +X compinit && compinit
fi
autoload -U +X bashcompinit && bashcompinit

` + bashCompletionScript(completion)
}

func fishCompletionScript(completion completionData) string {
	var script strings.Builder
	script.WriteString(`# fish completion for Deriba, written by deriba completion fish.
# Load it with: deriba completion fish | source

function __deriba_targets
    set -l tokens (commandline -opc)
    set -l index (contains -i -- --config $tokens)
    if test -n "$index"; and test (count $tokens) -gt $index
        deriba completion targets --config $tokens[(math $index + 1)] 2>/dev/null
    else
        deriba completion targets 2>/dev/null
    end
end

complete -c deriba -f
`)
	fishArguments := map[string]string{
		"targets":     "-a '(__deriba_targets)'",
		"commands":    "-a '" + completion.commandNames() + "'",
		"probe-types": "-a '" + strings.Join(completion.probeTypes, " ") + "'",
		"files":       "-F",
	}
	for _, command := range completion.commands {
		fmt.Fprintf(&script, "complete -c deriba -n __fish_use_subcommand -a %s -d %s\n", command.name, fishQuote(command.summary))
		condition := "__fish_seen_subcommand_from " + command.name
		for _, optionName := range command.options {
			line := fmt.Sprintf("complete -c deriba -n '%s' -l %s", condition, optionName)
			if slices.Contains(command.optionsWithValues, optionName) {
				line += " -r"
				choices := completion.optionChoices[optionName]
				if argument, isKind := fishArguments[choices]; isKind {
					line += " " + argument
				} else if choices != "" {
					line += " -a '" + choices + "'"
				}
			}
			script.WriteString(line + "\n")
		}
		if len(command.subcommands) > 0 {
			fmt.Fprintf(&script, "complete -c deriba -n '%s; and not __fish_seen_subcommand_from %s' -a '%s'\n",
				condition, strings.Join(command.subcommands, " "), strings.Join(command.subcommands, " "))
		}
		if argument, isKind := fishArguments[command.argument]; isKind {
			fmt.Fprintf(&script, "complete -c deriba -n '%s' %s\n", condition, argument)
		} else if command.argument != "" {
			fmt.Fprintf(&script, "complete -c deriba -n '%s' -a '%s'\n", condition, command.argument)
		}
	}
	return script.String()
}

func fishQuote(text string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), "'", `\'`) + "'"
}
