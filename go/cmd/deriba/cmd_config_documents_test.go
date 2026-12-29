package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// requireNoDocument requires that a command failed with a message on standard error and did not write to
// standard output.
func requireNoDocument(t *testing.T, r cliResult, wantExitCode int, wantMessage string) {
	t.Helper()
	if r.exitCode != wantExitCode || r.stdout != "" || !strings.Contains(r.stderr, wantMessage) {
		t.Fatalf("exit code %d, want %d with %q on standard error alone:\nstdout:\n%s\nstderr:\n%s", r.exitCode, wantExitCode, wantMessage, r.stdout, r.stderr)
	}
}

func TestConfigCheckDocument(t *testing.T) {
	home := t.TempDir()
	_, withoutDatabase, _ := strings.Cut(fmt.Sprintf(exampleConfig, 9), "pings = 5\n")
	path := writeConfig(t, home, "*** General ***\nstepp = 3\n"+withoutDatabase)
	r := runCLI(t, home, "config", "check", "--json")
	requireSuccess(t, r)
	want := fmt.Sprintf(`{
  "alert_count": 1,
  "configuration_path": %[1]q,
  "data_directory": %[2]q,
  "errors": [],
  "is_valid": true,
  "measured_target_count": 2,
  "probe_count": 1,
  "warnings": [
    {
      "position": {
        "file": %[1]q,
        "line": 2
      },
      "message": "unknown setting \"stepp\" in the section General. Deriba ignores this line"
    }
  ]
}
`, path, filepath.Join(home, ".local", "share", "deriba"))
	if r.stdout != want {
		t.Fatalf("document:\n%s\nwant:\n%s", r.stdout, want)
	}
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba config check`", 0)

	// With --strict, the warning is an error, so the document does not contain numbers.
	r = runCLI(t, home, "config", "check", "--strict", "--json")
	var document configCheckDocument
	decodeDocument(t, r, &document)
	if r.exitCode != exitFailure || document.IsValid || len(document.Errors) != 1 || len(document.Warnings) != 0 ||
		document.AlertCount != nil || document.DataDirectory != nil || document.MeasuredTargetCount != nil || document.ProbeCount != nil {
		t.Errorf("exit code %d with the document\n%s", r.exitCode, r.stdout)
	}
	requireContains(t, r.stdout, `"warnings": []`)
}

func TestConfigCheckHasNoDocumentForAFileThatCannotBeRead(t *testing.T) {
	home := t.TempDir()
	requireNoDocument(t, runCLI(t, home, "config", "check", "--json"), exitFailure, "does not exist. Run `deriba config init`")
	requireNoDocument(t, runCLI(t, home, "config", "check", "--json", "--config", home), exitFailure, "cannot read the configuration: ")
	requireNoDocument(t, runCLI(t, home, "config", "check", "--json", "extra"), exitUsage, "does not take positional arguments")
}

func TestConfigExplainDocument(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	for wantIdentifiers, queries := range map[string][]string{
		"Internet.Cloudflare Internet.Quad9": nil,
		"Internet.Quad9 Internet":            {"Quad9", "/Internet"},
	} {
		r := runCLI(t, home, append([]string{"config", "explain", "--json"}, queries...)...)
		requireSuccess(t, r)
		requireDocumentedForm(t, r.stdout, "json.md", "`deriba config explain`", 0)
		var document configExplainDocument
		decodeDocument(t, r, &document)
		var identifiers []string
		for _, target := range document.Targets {
			identifiers = append(identifiers, target.TargetIdentifier)
		}
		if strings.Join(identifiers, " ") != wantIdentifiers {
			t.Errorf("targets %v for the queries %v, want %s", identifiers, queries, wantIdentifiers)
		}
	}
	// A configuration can contain groups without targets.
	writeConfig(t, home, "*** Targets ***\nprobe = ICMP\n+ Group\n")
	r := runCLI(t, home, "config", "explain", "--json")
	requireSuccess(t, r)
	requireContains(t, r.stdout, `"targets": []`)

	requireNoDocument(t, runCLI(t, home, "config", "explain", "--json", "Group", "Nowhere"), exitFailure, `unknown target "Nowhere"`)
	writeConfig(t, home, "*** Targets ***\nprobe = ICPM\n+ A\nhost = 192.0.2.1\n")
	requireNoDocument(t, runCLI(t, home, "config", "explain", "--json"), exitFailure, `unknown probe "ICPM"`)
}

func TestConfigPathsDocument(t *testing.T) {
	home := t.TempDir()
	path := writeConfig(t, home, fmt.Sprintf(exampleConfig, 9))
	r := runCLIWithShortState(t, home, "config", "paths", "--json")
	requireSuccess(t, r)
	requireDocumentedForm(t, r.stdout, "json.md", "`deriba config paths`", 0)
	var document configPathsDocument
	decodeDocument(t, r, &document)
	want := configPath{
		Kind:          pathConfigurationFile,
		Path:          path,
		Exists:        true,
		ChosenBecause: "the XDG default, ~/.config",
	}
	if document.Problem != "" || document.Paths[0] != want {
		t.Errorf("problem %q and first path %+v, want no problem and %+v", document.Problem, document.Paths[0], want)
	}
	wantCount := 7
	if runtime.GOOS == "darwin" {
		wantCount = 9
	}
	kinds := map[pathKind]bool{}
	for _, path := range document.Paths {
		_, err := os.Stat(path.Path)
		if path.Exists != (err == nil) || path.ChosenBecause == "" {
			t.Errorf("wrong path %+v", path)
		}
		kinds[path.Kind] = true
	}
	if len(document.Paths) != wantCount || len(kinds) != wantCount {
		t.Errorf("%d paths with %d kinds, want %d", len(document.Paths), len(kinds), wantCount)
	}

	// Both the table and the document report a socket path that is too long.
	longState := map[string]string{"HOME": home, "XDG_STATE_HOME": filepath.Join(home, strings.Repeat("long", 40))}
	text := runWithEnvironment(longState, "config", "paths")
	requireSuccess(t, text)
	r = runWithEnvironment(longState, "config", "paths", "--json")
	requireSuccess(t, r)
	decodeDocument(t, r, &document)
	if !strings.HasPrefix(document.Problem, "The recorder cannot start, because ") || !strings.HasSuffix(text.stdout, "\n\n"+document.Problem+"\n") {
		t.Errorf("problem %q, want the last line of\n%s", document.Problem, text.stdout)
	}
}
