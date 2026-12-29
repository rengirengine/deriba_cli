package agents

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"deriba/internal/repair"
)

func TestWhoAllowsATask(t *testing.T) {
	home := t.TempDir()
	yes := Settings{Level: LevelChange, Folder: "/mine", Connection: "Example"}
	managed := func(level string) repair.CompanyRules {
		return repair.CompanyRules{IsManaged: true, AgentTasks: level, AgentFolder: "~/Shop"}
	}
	alone := repair.CompanyRules{Level: repair.LevelAlone}
	shop := filepath.Join(home, "Shop")
	for name, test := range map[string]struct {
		settings    Settings
		hasAnswered bool
		profile     repair.CompanyRules
		level       Level
		folder      string
	}{
		"nobody answered":                      {Settings{}, false, alone, LevelNever, ""},
		"the user agreed":                      {yes, true, alone, LevelChange, "/mine"},
		"the user agreed for another company":  {Settings{Level: LevelLook, Connection: "Before"}, true, alone, LevelNever, ""},
		"an unknown level":                     {Settings{Level: "everything", Connection: "Example"}, true, alone, LevelNever, ""},
		"a profile without the setting":        {yes, true, managed(""), LevelNever, shop},
		"a profile with an unknown level":      {yes, true, managed("root"), LevelNever, shop},
		"a profile that allows it":             {Settings{}, false, managed("change"), LevelChange, shop},
		"a profile that allows less":           {yes, true, managed("look"), LevelLook, shop},
		"a user who forbade it, and a profile": {Settings{Level: LevelNever}, true, managed("change"), LevelNever, shop},
	} {
		got := Decide(test.settings, test.hasAnswered, test.profile, "Example", home)
		if got.Level != test.level || got.Folder != test.folder {
			t.Errorf("%s: got %q in %q, want %q in %q", name, got.Level, got.Folder, test.level, test.folder)
		}
	}
}

func TestDamagedSettingsAllowNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents.json")
	if _, hasAnswered := ReadSettings(path); hasAnswered {
		t.Error("a missing file is an answer")
	}
	err := Settings{Level: LevelLook, Connection: "Example"}.Write(path)
	settings, hasAnswered := ReadSettings(path)
	if err != nil || !hasAnswered || settings.Level != LevelLook {
		t.Errorf("got %+v (%v)", settings, err)
	}
	err = os.WriteFile(path, []byte(`{"level": "look"`), 0o600)
	settings, hasAnswered = ReadSettings(path)
	if err != nil || !hasAnswered || settings.Level != LevelNever {
		t.Errorf("a damaged file gives %+v (%v)", settings, err)
	}
}

func TestAProgramThatOthersCanChangeDoesNotRun(t *testing.T) {
	directory := realDirectory(t)
	bin, versions := filepath.Join(directory, "bin"), filepath.Join(directory, "versions")
	program, link := filepath.Join(versions, "2.1"), filepath.Join(bin, "claude")
	err := errors.Join(os.Mkdir(bin, 0o755), os.Mkdir(versions, 0o755), os.WriteFile(program, nil, 0o755), os.Symlink("../versions/2.1", link))
	if err != nil {
		t.Fatal(err)
	}
	programs := FindPrograms([]string{"bin", bin})
	if programs[Claude] != link || programs[Codex] != "" {
		t.Fatalf("found %v", programs)
	}
	permission := Permission{Programs: programs}
	if installed := permission.Installed(); !slices.Equal(installed, []Name{Claude}) {
		t.Errorf("installed are %v", installed)
	}
	for _, path := range []string{program, versions, bin} {
		err = os.Chmod(path, 0o777)
		if err != nil {
			t.Fatal(err)
		}
		if installed := permission.Installed(); len(installed) > 0 {
			t.Errorf("other users can change %s, but it still counts", path)
		}
		err = os.Chmod(path, 0o755)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestACompanyWorksOnlyInAFolderForWork(t *testing.T) {
	home := realDirectory(t)
	for _, name := range []string{"Shop", "Library/Keychains", ".ssh", "Shared", "Shop/.git"} {
		err := os.MkdirAll(filepath.Join(home, name), 0o700)
		if err != nil {
			t.Fatal(err)
		}
	}
	err := errors.Join(
		os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, "Link")), os.Chmod(filepath.Join(home, "Shared"), 0o777),
		os.WriteFile(filepath.Join(home, "file"), nil, 0o600),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = CheckFolder(filepath.Join(home, "Shop"), home); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"", "Library", "Library/Keychains", ".ssh", "Shop/.git", "Link", "Shared", "file", "missing", "..", "../.."} {
		if CheckFolder(filepath.Join(home, name), home) == nil {
			t.Errorf("a company can work in %q", name)
		}
	}
	if CheckFolder("Shop", home) == nil || CheckFolder("/", home) == nil {
		t.Error("a relative folder or the whole disk is allowed")
	}
}

func TestATextShowsEverythingAndNoSecrets(t *testing.T) {
	for text, want := range map[string]string{
		"Two\r\nlines\tand \x1b[2Ja color":           "Two\nlines and [2Ja color",
		"Delete the cache\u200b\U000e0064\u202e.":    "Delete the cache.",
		"The key is sk-ant-api03-abcdefghijklmnop12": "The key is [secret]",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789!":  "[secret]!",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nabc":   "[secret]",
		"AKIAABCDEFGHIJKLMNOP and risk-taking":       "[secret] and risk-taking",
		"six characters":                             "six c…",
	} {
		longest := 100
		if text == "six characters" {
			longest = 6
		}
		if got := clean(text, longest); got != want {
			t.Errorf("%q became %q, want %q", text, got, want)
		}
	}
}

func TestOnlyAccountsOfCompaniesPayForTasks(t *testing.T) {
	for signIn, want := range map[string]Reason{
		signedInWithKey: "",
		`echo '{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "team"}'`:       "",
		`echo '{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "enterprise"}'`: "",
		`echo '{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "max"}'`:        ReasonPersonalPlan,
		`echo '{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "new"}'`:        ReasonPersonalPlan,
		`echo '{"loggedIn": true, "authMethod": "oauth_token"}'`:                                 ReasonPersonalPlan,
		`echo '{"loggedIn": false, "authMethod": "none"}'; exit 1`:                               ReasonNotSignedIn,
		"echo hello": ReasonFailed,
	} {
		office := openOffice(t)
		office.write(t, "claude-sign-in", signIn)
		var problem Problem
		errors.As(office.worker.Toolbox.Check(t.Context(), Claude, office.permission), &problem)
		if problem.Reason != want {
			t.Errorf("%s: got %q, want %q", signIn, problem.Reason, want)
		}
	}
	office := openOffice(t)
	office.write(t, "codex-sign-in", "exit 1")
	var problem Problem
	if !errors.As(office.worker.Toolbox.Check(t.Context(), Codex, office.permission), &problem) || problem.Reason != ReasonNotSignedIn {
		t.Errorf("codex without a sign-in: %+v", problem)
	}
}

func TestClaudeGetsNeitherAShellNorTheWeb(t *testing.T) {
	toolbox := Toolbox{Deriba: "/opt/deriba/bin/deriba", Variables: map[string]string{"HOME": "/Users/anna"}}
	for _, hasFolder := range []bool{false, true} {
		for _, level := range []Level{LevelLook, LevelChange} {
			arguments := strings.Join(toolbox.argumentsOfClaude(hasFolder, level), "\n")
			for _, forbidden := range []string{"Bash", "WebFetch", "WebSearch", "check_website", "show_repair", "dangerously"} {
				if strings.Contains(arguments, forbidden) {
					t.Errorf("the arguments contain %s: %s", forbidden, arguments)
				}
			}
			if canRead := strings.Contains(arguments, "--tools\nRead,Grep,Glob"); canRead != hasFolder {
				t.Errorf("with a folder: %v, but Claude Code can read files: %v", hasFolder, canRead)
			}
		}
	}
}
