package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"deriba/internal/safefile"
)

func (toolbox Toolbox) checkCodex(ctx context.Context, program string) error {
	_, err := toolbox.process(program, "login", "status").run(ctx)
	if err != nil {
		return Problem{ReasonNotSignedIn, "it is not signed in to an account. Run `codex login`"}
	}
	return nil
}

func (toolbox Toolbox) runCodex(ctx context.Context, program string, folder string, desk string, level Level, order string) (answer, error) {
	schemaPath, answerPath := filepath.Join(desk, "schema.json"), filepath.Join(desk, "answer.json")
	err := os.WriteFile(schemaPath, []byte(schemaOfAnswer), 0o600)
	if err != nil {
		return answer{}, err
	}
	run := toolbox.process(program, toolbox.argumentsOfCodex(folder, level, schemaPath, answerPath)...)
	run.input, run.directory = order, folder
	_, err = run.run(ctx)
	if err != nil {
		return answer{}, errors.Join(errors.New("codex ended without a result"), err)
	}
	content, err := safefile.Read(answerPath, longestOutput)
	var result answer
	if err != nil || json.Unmarshal(content, &result) != nil {
		return answer{}, errors.Join(errors.New("codex did not return a result"), err)
	}
	return result, nil
}

// argumentsOfCodex configures the sandbox of Codex. Its commands have no network access and can write only in
// the folder. They can read all files of the user account, which the user permitted.
func (toolbox Toolbox) argumentsOfCodex(folder string, level Level, schemaPath string, answerPath string) []string {
	sandbox := "read-only"
	if level == LevelChange {
		sandbox = "workspace-write"
	}
	arguments := []string{
		"exec", "--sandbox", sandbox, "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules",
		"--output-schema", schemaPath, "-o", answerPath, "-C", folder,
	}
	for _, setting := range []string{
		`approval_policy="never"`,
		`web_search="disabled"`,
		"features.apps=false",
		"features.hooks=false",
		// This makes Codex ignore the file AGENTS.md in the folder.
		"project_doc_max_bytes=0",
		"sandbox_workspace_write.network_access=false",
		"sandbox_workspace_write.exclude_slash_tmp=true",
		"sandbox_workspace_write.exclude_tmpdir_env_var=true",
		"mcp_servers.deriba.command=" + inJSON(toolbox.Deriba),
		`mcp_servers.deriba.args=["mcp"]`,
		"mcp_servers.deriba.enabled_tools=" + inJSON(measurements()),
		`mcp_servers.deriba.default_tools_approval_mode="approve"`,
	} {
		arguments = append(arguments, "-c", setting)
	}
	for name, value := range toolbox.Variables {
		arguments = append(arguments, "-c", "mcp_servers.deriba.env."+name+"="+inJSON(value))
	}
	return append(arguments, "-")
}
