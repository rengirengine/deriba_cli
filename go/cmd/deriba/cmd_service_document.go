package main

import "os"

// serviceDryRunDocument is the JSON document of `deriba service install` and `deriba service uninstall` with
// --dry-run. Its fields are in the alphabetical order of their JSON names.
type serviceDryRunDocument struct {
	// CommandsAfter run after the service file is written or removed.
	CommandsAfter [][]string `json:"commands_after"`
	// CommandsBefore stop the service before its file is written or removed.
	CommandsBefore [][]string `json:"commands_before"`
	// ServiceFileContent is null for uninstall.
	ServiceFileContent *string `json:"service_file_content"`
	ServiceFileExists  bool    `json:"service_file_exists"`
	ServiceFilePath    string  `json:"service_file_path"`
	// ServiceManager is launchd or systemd.
	ServiceManager string `json:"service_manager"`
}

// newServiceDryRunDocument returns the document for an installation, or for a removal if fileContent is nil.
func newServiceDryRunDocument(definition serviceDefinition, fileContent *string, commandsAfter [][]string) serviceDryRunDocument {
	_, err := os.Stat(definition.filePath)
	return serviceDryRunDocument{
		CommandsAfter:      commandsAfter,
		CommandsBefore:     definition.unloadCommands,
		ServiceFileContent: fileContent,
		ServiceFileExists:  err == nil,
		ServiceFilePath:    definition.filePath,
		ServiceManager:     definition.managerName,
	}
}

// newServiceDocumentProblem returns the usage problem of --json without --dry-run.
func newServiceDocumentProblem(subcommandName string) *usageProblem {
	return newUsageProblem("service %s prints a JSON document only with --dry-run. Add --dry-run or remove --json", subcommandName)
}
