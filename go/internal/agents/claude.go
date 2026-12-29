package agents

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

const (
	// mostTurns and mostDollars (US dollars) limit a run of Claude Code that does not make progress.
	mostTurns   = "30"
	mostDollars = "2"
)

// switchesOfClaude prevents Claude Code from reading the memory and the settings of the user. It also
// prevents the task of the company from attaching files with @.
func switchesOfClaude() []string {
	return []string{
		"CLAUDE_CODE_RESTRICTED=1",
		"CLAUDE_CODE_DISABLE_CLAUDE_MDS=1",
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		"CLAUDE_CODE_DISABLE_ATTACHMENTS=1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	}
}

func (toolbox Toolbox) claudeProcess(program string, arguments ...string) process {
	process := toolbox.process(program, arguments...)
	process.environment = append(process.environment, switchesOfClaude()...)
	return process
}

// checkClaude checks the type of the account. Anthropic does not permit other products to use the personal
// plan of a user, so only API keys and company plans are allowed.
func (toolbox Toolbox) checkClaude(ctx context.Context, program string) error {
	// If the user is not signed in, the program fails but still prints the status.
	output, _ := toolbox.claudeProcess(program, "auth", "status", "--json").run(ctx)
	var status struct {
		LoggedIn         bool   `json:"loggedIn"`
		AuthMethod       string `json:"authMethod"`
		SubscriptionType string `json:"subscriptionType"`
	}
	if json.Unmarshal([]byte(output), &status) != nil {
		return Problem{ReasonFailed, "it did not report which account is signed in"}
	}
	if !status.LoggedIn {
		return Problem{ReasonNotSignedIn, "it is not signed in to an account. Run `claude auth login --console`"}
	}
	hasPlanOfCompany := status.AuthMethod == "claude.ai" && slices.Contains([]string{"team", "enterprise"}, status.SubscriptionType)
	// A restricted run ignores the settings of the user, so api_key_helper and third_party can come only from
	// the settings of the company.
	hasKey := slices.Contains([]string{"api_key", "api_key_helper", "third_party"}, status.AuthMethod)
	if !hasPlanOfCompany && !hasKey {
		return Problem{ReasonPersonalPlan, "it requires an API key or a Team or Enterprise plan. Anthropic does not permit these tasks with a personal plan. Run `claude auth login --console` to sign in to an API account"}
	}
	return nil
}

func (toolbox Toolbox) runClaude(ctx context.Context, program string, folder string, desk string, level Level, order string) (answer, error) {
	run := toolbox.claudeProcess(program, toolbox.argumentsOfClaude(folder != "", level)...)
	run.input, run.directory = order, desk
	if folder != "" {
		run.directory = folder
	}
	output, err := run.run(ctx)
	var result struct {
		IsError bool    `json:"is_error"`
		Result  string  `json:"result"`
		Output  *answer `json:"structured_output"`
	}
	if json.Unmarshal([]byte(output), &result) != nil {
		return answer{}, errors.Join(errors.New("claude did not return a result"), err)
	}
	if err != nil || result.IsError || result.Output == nil {
		// Result contains the error message, for example that the account has no credit.
		return answer{Answer: result.Result}, errors.Join(errors.New("claude ended without a result"), err)
	}
	return *result.Output, nil
}

// argumentsOfClaude allows neither a shell nor web access.
func (toolbox Toolbox) argumentsOfClaude(hasFolder bool, level Level) []string {
	var tools []string
	if hasFolder {
		tools = []string{"Read", "Grep", "Glob"}
		if level == LevelChange {
			tools = append(tools, "Edit", "Write")
		}
	}
	allowed := slices.Clone(tools)
	for _, tool := range measurements() {
		allowed = append(allowed, "mcp__deriba__"+tool)
	}
	servers := map[string]any{"mcpServers": map[string]any{
		"deriba": map[string]any{"command": toolbox.Deriba, "args": []string{"mcp"}, "env": toolbox.Variables},
	}}
	settings := map[string]any{
		"enableArtifact":  false,
		"disableAllHooks": true,
		"permissions": map[string]any{
			"blockReadsOutsideWorkingDirectories":  true,
			"blockWritesOutsideWorkingDirectories": true,
			"deny":                                 filesWithSecrets(),
		},
	}
	return []string{
		"-p", "--restricted",
		"--strict-mcp-config", "--mcp-config", inJSON(servers),
		"--tools", strings.Join(tools, ","), "--allowedTools", strings.Join(allowed, ","),
		"--permission-mode", "dontAsk", "--permission-prompts", "none",
		"--no-session-persistence", "--disable-slash-commands", "--no-chrome",
		"--output-format", "json", "--json-schema", schemaOfAnswer,
		"--max-turns", mostTurns, "--max-budget-usd", mostDollars,
		"--settings", inJSON(settings),
	}
}

// filesWithSecrets returns rules for files that usually contain secrets. Claude Code neither reads nor
// changes these files, even inside the folder.
func filesWithSecrets() []string {
	rules := []string{"Read(~/.ssh/**)", "Read(~/.aws/**)"}
	for _, name := range []string{
		".env", ".env.*", ".envrc", "*.pem", "*.key", "*.p12", "*.pfx", "*.kdbx", "id_rsa*", "id_ecdsa*", "id_ed25519*",
		".netrc", ".npmrc", ".pypirc", ".git-credentials", ".git/config", ".ssh/**", ".aws/**", "*.tfstate",
	} {
		rules = append(rules, "Read(**/"+name+")")
	}
	return rules
}
