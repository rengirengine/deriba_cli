package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceDryRunDocument(t *testing.T) {
	home := t.TempDir()
	configurationPath := writeConfig(t, home, "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Cloudflare\nhost = 1.1.1.1\n")

	r := runServiceCLI(t, home, "service", "install", "--dry-run", "--json")
	requireSuccess(t, r)
	var install serviceDryRunDocument
	decodeDocument(t, r, &install)
	if install.ServiceFileContent == nil || !strings.Contains(*install.ServiceFileContent, configurationPath) {
		t.Errorf("the file of the service must contain the path of the configuration:\n%s", r.stdout)
	}
	if len(install.CommandsBefore) == 0 || len(install.CommandsAfter) == 0 || install.ServiceFileExists {
		t.Errorf("document of a service that is not installed:\n%s", r.stdout)
	}
	_, err := os.Stat(install.ServiceFilePath)
	if err == nil || !strings.HasPrefix(install.ServiceFilePath, home) {
		t.Errorf("--dry-run must not write the service file %s", install.ServiceFilePath)
	}

	// The text output must contain the same file and commands.
	text := runServiceCLI(t, home, "service", "install", "--dry-run")
	requireContains(t, text.stdout, install.ServiceFilePath, *install.ServiceFileContent, "If the login service is running, Deriba would first stop it with this command:",
		"  "+strings.Join(install.CommandsBefore[0], " "), "  "+strings.Join(install.CommandsAfter[0], " "))

	err = os.MkdirAll(filepath.Dir(install.ServiceFilePath), 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(install.ServiceFilePath, []byte("installed\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	r = runServiceCLI(t, home, "service", "uninstall", "--dry-run", "--json")
	requireSuccess(t, r)
	var uninstall serviceDryRunDocument
	decodeDocument(t, r, &uninstall)
	if uninstall.ServiceFilePath != install.ServiceFilePath || !uninstall.ServiceFileExists || uninstall.ServiceFileContent != nil {
		t.Errorf("document of an installed service:\n%s", r.stdout)
	}
	if strings.Contains(r.stdout, `"commands_after": null`) {
		t.Errorf("an empty list must be [] instead of null:\n%s", r.stdout)
	}
	_, err = os.Stat(uninstall.ServiceFilePath)
	if err != nil {
		t.Errorf("--dry-run must not remove the service file: %v", err)
	}
}

// --json without --dry-run must not install or remove the service.
func TestServiceDocumentRequiresDryRun(t *testing.T) {
	home := t.TempDir()
	for _, subcommand := range []string{"install", "uninstall"} {
		r := runServiceCLI(t, home, "service", subcommand, "--json")
		requireNoDocument(t, r, exitUsage, "service "+subcommand+" prints a JSON document only with --dry-run. Add --dry-run or remove --json")
	}
}
