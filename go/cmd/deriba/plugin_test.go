package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestThePluginsFitTheProgram checks the plugin for Claude Code and Codex in plugins/deriba.
func TestThePluginsFitTheProgram(t *testing.T) {
	plugin := filepath.Join("..", "..", "..", "plugins", "deriba")
	read := func(name string, document any) {
		t.Helper()
		err := json.Unmarshal([]byte(readFile(t, filepath.Join(plugin, name))), document)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var servers struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	read(".mcp.json", &servers)
	server := servers.MCPServers["deriba"]
	if server.Command != "deriba" || !slices.Equal(server.Args, []string{"mcp"}) {
		t.Errorf("the plugin starts %q %q", server.Command, server.Args)
	}
	var ofClaude, ofCodex struct{ Name, Version, Description string }
	read(".claude-plugin/plugin.json", &ofClaude)
	read(".codex-plugin/plugin.json", &ofCodex)
	if ofClaude != ofCodex || ofClaude.Version == "" {
		t.Errorf("Claude Code gets %+v, and Codex %+v", ofClaude, ofCodex)
	}

	ofServer, ofClient := mcp.NewInMemoryTransports()
	_, err := newMCPServer(&invocation{}).Connect(t.Context(), ofServer, nil)
	if err != nil {
		t.Fatal(err)
	}
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ofClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	tools, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	skill := readFile(t, filepath.Join(plugin, "skills", "internet-connection", "SKILL.md"))
	for _, tool := range tools.Tools {
		requireContains(t, skill, "`"+tool.Name+"`")
	}
}
