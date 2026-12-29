package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCompletionScripts(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, starterConfiguration)
	commandNames := strings.Fields(newCompletionData(allCommands()).commandNames())
	if slices.Contains(commandNames, "worker") || !slices.Contains(commandNames, "completion") {
		t.Fatalf("the scripts complete the commands %q, which must include completion but not the hidden worker", commandNames)
	}
	for _, shell := range completionShells {
		r := runCLI(t, home, "completion", shell)
		requireSuccess(t, r)
		requireContains(t, r.stdout, "deriba completion targets", "send-test", "TCPPing", "alert_raised")
		shellPath, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		check := exec.Command(shellPath, "-n")
		check.Stdin = strings.NewReader(r.stdout)
		output, err := check.CombinedOutput()
		if err != nil {
			t.Fatalf("%s -n: %v\n%s", shell, err, output)
		}
	}
	r := runCLI(t, home, "completion", "targets")
	requireSuccess(t, r)
	if r.stdout != "Local.Gateway\nInternet.Cloudflare\nInternet.Google\nInternet.Quad9\nWeb.Apple\n" {
		t.Fatalf("completion targets:\n%s", r.stdout)
	}
	r = runCLI(t, home, "completion", "bsh")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `SHELL must be bash, zsh or fish (did you mean "bash"?)`) {
		t.Fatalf("misspelled shell: %+v", r)
	}
}

// bash and zsh complete paths themselves. They escape spaces and add a slash to directories.
func TestTheBashScriptCompletesPathsAndTargets(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	script := bashCompletionScript(newCompletionData(allCommands())) + `
deriba() { echo "Internet.A"; [[ $4 == "$HOME/other.conf" ]] && echo "Internet.Other"; }
complete_words() { COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); _deriba; echo "${COMPREPLY[*]}"; }
complete_words deriba export Internet.A --output my
complete_words deriba show --config '~/other.conf' Int
complete_words deriba show Int
complete -p deriba
`
	command := exec.Command(bash, "--norc", "--noprofile", "-c", script)
	command.Dir = t.TempDir()
	command.Env = []string{"HOME=/Users/me"}
	err = os.WriteFile(filepath.Join(command.Dir, "my file.csv"), nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.CombinedOutput()
	const want = "\nInternet.A Internet.Other\nInternet.A\ncomplete -o default -F _deriba deriba\n"
	if err != nil || string(output) != want {
		t.Errorf("bash prints %q (%v), want %q", output, err, want)
	}
}

func TestCompletionScriptsReadTheEntryAndTheSynopsisOfACommand(t *testing.T) {
	completion := newCompletionData([]command{
		{
			name:     "paint",
			usage:    "usage: deriba paint TARGET [--mode fast|slow] [--output FILE] [--wide]\n\nPaint a target.",
			argument: "targets",
		},
	})
	requireContains(t, bashCompletionScript(completion),
		`options="--mode --output --wide --help"`,
		`options_with_values=" mode output "`,
		`argument="targets"`,
		`mode) _deriba_complete_value "fast slow" "$current" ;;`)
	requireContains(t, fishCompletionScript(completion),
		"complete -c deriba -n '__fish_seen_subcommand_from paint' -l mode -r -a 'fast slow'",
		"complete -c deriba -n '__fish_seen_subcommand_from paint' -a '(__deriba_targets)'")
}
