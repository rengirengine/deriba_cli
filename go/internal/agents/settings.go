// Package agents runs tasks of a company with the Claude Code or Codex installation of the user of this Mac.
// The user or the configuration profile of the company must allow this first.
//
// An attacker could control the server of the company, and a file in the folder could contain a prompt
// injection. For this reason, Claude Code has no shell, and Codex runs its commands in a sandbox. A task that
// changes files implements only a proposal that is stored on this Mac, and each run has narrow limits.
package agents

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"deriba/internal/repair"
	"deriba/internal/safefile"
)

// Level is the maximum permission of a company.
type Level string

const (
	// LevelNever does not allow tasks.
	LevelNever Level = "never"
	// LevelLook allows an agent to read files.
	LevelLook Level = "look"
	// LevelChange also allows an agent to implement its approved proposal in the folder.
	LevelChange Level = "change"
)

// lowest returns the more restrictive level. An unknown level counts as LevelNever.
func lowest(one Level, other Level) Level {
	levels := []Level{LevelNever, LevelLook, LevelChange}
	return levels[max(0, min(slices.Index(levels, one), slices.Index(levels, other)))]
}

// Settings contains the decision of the user.
type Settings struct {
	Level Level `json:"level"`
	// Folder is the folder in which agents may work. If it is empty, they can read only the measurements.
	Folder string `json:"folder"`
	// Connection is the connection to the company that received the permission (see company.State). Another
	// company needs a new permission, even if it has the same name.
	Connection string `json:"connection"`
	// Programs contains the paths of the agents at the time of the permission. A program that is added to PATH
	// later is not used.
	Programs map[Name]string `json:"programs"`
}

// longestSettings is the size limit in bytes. Normal files are much smaller.
const longestSettings = 1 << 16

// ReadSettings returns false if the user has not made a decision yet. A damaged file does not allow tasks.
func ReadSettings(path string) (Settings, bool) {
	content, err := safefile.Read(path, longestSettings)
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{Level: LevelNever}, false
	}
	var settings Settings
	if err != nil || json.Unmarshal(content, &settings) != nil {
		return Settings{Level: LevelNever}, true
	}
	return settings, true
}

// Write creates a file that only the user can read.
func (settings Settings) Write(path string) error { return writePrivately(path, settings) }

func writePrivately(path string, document any) error {
	content, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return err
	}
	return safefile.Sync((*os.File).Sync).CreateFileWith(path, func(file *os.File) error {
		// Set the mode before writing the content, so that other users cannot read it in between.
		err := file.Chmod(0o600)
		_, writeErr := file.Write(append(content, '\n'))
		return errors.Join(err, writeErr)
	})
}

// Permission contains the current permission of the company.
type Permission struct {
	Level    Level
	Folder   string
	Programs map[Name]string
}

// Decide combines the decision of the user with the configuration profile. The profile sets the maximum level
// and suffices as permission if the user has not decided. The user can always refuse.
func Decide(settings Settings, hasAnswered bool, profile repair.CompanyRules, connection string, home string) Permission {
	if !profile.IsManaged {
		if !hasAnswered || settings.Connection == "" || settings.Connection != connection {
			return Permission{Level: LevelNever}
		}
		return Permission{Level: lowest(settings.Level, LevelChange), Folder: settings.Folder, Programs: settings.Programs}
	}
	permission := Permission{Level: lowest(Level(profile.AgentTasks), LevelChange), Folder: profile.AgentFolder, Programs: settings.Programs}
	if below, isInHome := strings.CutPrefix(profile.AgentFolder, "~/"); isInHome {
		permission.Folder = filepath.Join(home, below)
	}
	if !hasAnswered {
		permission.Programs = FindPrograms(UsualDirectories(home))
		return permission
	}
	permission.Level = lowest(permission.Level, settings.Level)
	return permission
}

// UsualDirectories returns the directories in which the installers of the agents place their programs.
func UsualDirectories(home string) []string {
	return []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin"}
}
