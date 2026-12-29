package main

import (
	"os"
	"strings"
	"testing"

	"deriba/internal/wiki"
)

func TestTheHelpShowsTheWiki(t *testing.T) {
	home := t.TempDir()
	list := runCLI(t, home, "help", "wiki")
	requireSuccess(t, list)
	for _, page := range wiki.Pages() {
		requireContains(t, list.stdout, "  "+page.Name+" ", page.Summary)
	}
	page := runCLI(t, home, "help", "wiki", "laptops")
	requireSuccess(t, page)
	requireContains(t, page.stdout, "Laptops, VPNs and hotspots\n====")
	if runCLI(t, home, "help", "laptops").stdout != page.stdout {
		t.Error("`deriba help laptops` does not show the page")
	}
	// Commands have priority over pages with the same name.
	requireContains(t, runCLI(t, home, "help", "alerts").stdout, "usage: deriba alerts")
	unknown := runCLI(t, home, "help", "wiki", "laptop")
	if unknown.exitCode != exitUsage || !strings.Contains(unknown.stderr, `did you mean "laptops"?`) {
		t.Errorf("got %+v", unknown)
	}
}

func TestTheWikiListsEveryCommand(t *testing.T) {
	text, err := os.ReadFile("../../../wiki/commands.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range allCommands() {
		if !command.hidden && command.name != "help" && !strings.Contains(string(text), "`deriba "+command.name) {
			t.Errorf("wiki/commands.md does not list deriba %s", command.name)
		}
	}
}
