package repair

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"deriba/internal/safefile"
	"deriba/internal/system"
)

// Rules contains the permissions that the user and the company grant for repairs. Deriba writes the file from
// the responses of the user.
type Rules struct {
	// HarmlessAlone is the response to the question at the first start whether low-risk repairs may run
	// automatically. It is nil until the user responds.
	HarmlessAlone *bool `json:"harmless_alone"`
	// Alone contains the repairs that the user allowed to run automatically.
	Alone []ID `json:"alone"`
	// Never contains the repairs that Deriba must not offer.
	Never []ID `json:"never"`
	// NotAlone contains the repairs for which the user refused automatic runs. Deriba does not ask again.
	NotAlone []ID `json:"not_alone"`
	// Agreed counts the successful repairs that the user confirmed, for each repair.
	Agreed map[ID]int `json:"agreed"`
	// PausedUntilUnixSeconds is the end of a pause of all automatic repairs.
	PausedUntilUnixSeconds int64 `json:"paused_until_unix_seconds"`

	company CompanyRules
}

// CompanyRules contains the settings of a company. They take precedence over the settings of the user.
type CompanyRules struct {
	// IsManaged is true if a company manages Deriba on this computer.
	IsManaged bool
	Level     Level
	Never     []ID
	// Alone and PausedUntilUnixSeconds come from the server of the company, not from the profile.
	Alone                  []ID
	PausedUntilUnixSeconds int64
	// Link connects the computer to the company (see package company).
	Link string
	// IsLinkOfMac is true if the link comes from the profile for the whole Mac, which only administrators can
	// install.
	IsLinkOfMac bool
	// AgentTasks and AgentFolder are the settings for Claude Code and Codex (see package agents).
	AgentTasks  string
	AgentFolder string
}

// ServerRules contains the rules that administrators set in the dashboard.
type ServerRules struct {
	Level                  Level `json:"level"`
	Alone                  []ID  `json:"alone"`
	Never                  []ID  `json:"never"`
	PausedUntilUnixSeconds int64 `json:"paused_until_unix_seconds"`
}

// With adds the rules from the server. They can only restrict the rules of the profile, so an attacker who
// controls the server cannot exceed the limits of the profile.
func (company CompanyRules) With(server ServerRules) CompanyRules {
	company.IsManaged = true
	company.Level = lowest(company.Level, server.Level)
	company.Never = slices.Concat(company.Never, server.Never)
	company.Alone = server.Alone
	company.PausedUntilUnixSeconds = server.PausedUntilUnixSeconds
	return company
}

// Level is the maximum that a company allows.
type Level string

const (
	// LevelAdvise does not allow repairs.
	LevelAdvise Level = "advise"
	// LevelAsk allows repairs that the user confirms.
	LevelAsk Level = "ask"
	// LevelAlone also allows automatic repairs.
	LevelAlone Level = "alone"
)

// lowest returns the more restrictive level. An unknown level counts as LevelAdvise.
func lowest(one Level, other Level) Level {
	levels := []Level{LevelAdvise, LevelAsk, LevelAlone}
	return levels[max(0, min(slices.Index(levels, one), slices.Index(levels, other)))]
}

// confirmedRepairsBeforeQuestion is the number of confirmed repairs after which Deriba asks whether the repair may
// run automatically.
const confirmedRepairsBeforeQuestion = 3

// managedPreferences is the directory in which macOS stores the settings of configuration profiles. Only root
// can write to it.
var managedPreferences = "/Library/Managed Preferences"

const nameOfSettings = "org.deriba.plist"

// ProfileOfMac returns the file with the forced settings for all users of the Mac.
func ProfileOfMac() string { return filepath.Join(managedPreferences, nameOfSettings) }

// ReadCompanyRules reads the settings of the configuration profiles. A file with unknown values allows only
// advice, because an error must not grant more than the company intended.
//
// An administrator can install the profile for the Mac or, by mistake, for a single user. Both restrict the
// whole Mac, because all users share its connection. Only the profile for the Mac can allow tasks for Claude
// Code or Codex, because users can install profiles for themselves.
func ReadCompanyRules(ctx context.Context, runner system.Runner) CompanyRules {
	rules := CompanyRules{Level: LevelAlone}
	ofUsers, _ := filepath.Glob(filepath.Join(managedPreferences, "*", nameOfSettings))
	for _, path := range append([]string{ProfileOfMac()}, ofUsers...) {
		_, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		settings := CompanyRules{IsManaged: true, Level: LevelAdvise}
		text, err := runner.Run(ctx, "plutil", "-convert", "json", "-o", "-", path)
		if err == nil {
			settings = parseCompanyRules([]byte(text))
		}
		rules.IsManaged = true
		rules.Level = lowest(rules.Level, settings.Level)
		rules.Never = append(rules.Never, settings.Never...)
		rules.Link = cmp.Or(rules.Link, settings.Link)
		if path == ProfileOfMac() {
			rules.IsLinkOfMac = settings.Link != ""
			rules.AgentTasks, rules.AgentFolder = settings.AgentTasks, settings.AgentFolder
		}
	}
	return rules
}

func parseCompanyRules(content []byte) CompanyRules {
	settings := struct {
		RepairLevel  Level
		RepairsNever []ID
		CompanyLink  string
		AgentTasks   string
		AgentFolder  string
	}{RepairLevel: LevelAsk}
	err := json.Unmarshal(content, &settings)
	isKnown := slices.Contains([]Level{LevelAdvise, LevelAsk, LevelAlone}, settings.RepairLevel)
	for _, id := range settings.RepairsNever {
		_, exists := Find(id)
		isKnown = isKnown && exists
	}
	if err != nil || !isKnown {
		return CompanyRules{IsManaged: true, Level: LevelAdvise, Link: settings.CompanyLink}
	}
	return CompanyRules{
		IsManaged: true, Level: settings.RepairLevel, Never: settings.RepairsNever, Link: settings.CompanyLink,
		AgentTasks: settings.AgentTasks, AgentFolder: settings.AgentFolder,
	}
}

// ReadRules reads the rules of the user. If the file is missing, the user has not made a decision yet.
func ReadRules(path string, company CompanyRules) (Rules, error) {
	content, err := os.ReadFile(path)
	return parseRules(path, content, err, company)
}

func parseRules(path string, content []byte, err error, company CompanyRules) (Rules, error) {
	rules := Rules{company: company}
	if errors.Is(err, os.ErrNotExist) {
		return rules, nil
	}
	if err != nil {
		return rules, fmt.Errorf("Deriba cannot read your rules for repairs: %w", err)
	}
	err = json.Unmarshal(content, &rules)
	if err != nil {
		return Rules{company: company}, fmt.Errorf("the file %s with your rules for repairs is damaged (%w). Correct the file, or delete it to remove all rules", path, err)
	}
	return rules, nil
}

// longestRules is the size limit in bytes. Normal files are much smaller.
const longestRules = 1 << 20

// WithAdministrator adds the restrictions that an administrator set for all users of this Mac. The recorder
// can write to the directory of this file, so the file can only restrict. A damaged file forbids all repairs.
func (company CompanyRules) WithAdministrator(path string) CompanyRules {
	content, err := safefile.Read(path, longestRules)
	rules, err := parseRules(path, content, err, company)
	if err != nil {
		company.Level = LevelAdvise
		return company
	}
	company.Never = slices.Concat(company.Never, rules.Never)
	company.PausedUntilUnixSeconds = max(company.PausedUntilUnixSeconds, rules.PausedUntilUnixSeconds)
	return company
}

// Update reads the rules of the user again, changes them and writes them. Otherwise, a command that runs for
// minutes would overwrite changes that the user made in another window. Update does not replace a file that
// it cannot read.
func (rules *Rules) Update(path string, change func(rules *Rules)) error {
	directory := filepath.Dir(path)
	err := os.MkdirAll(directory, 0o700)
	if err != nil {
		return err
	}
	lock, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	if err != nil {
		return fmt.Errorf("Deriba cannot lock the directory %s to change your rules for repairs: %w", directory, err)
	}
	present, err := ReadRules(path, rules.company)
	if err != nil {
		return err
	}
	change(&present)
	*rules = present
	return rules.Write(path)
}

// Write writes the rules of the user, without those of the company.
func (rules Rules) Write(path string) error {
	content, err := json.MarshalIndent(rules, "", "  ")
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return err
	}
	return safefile.Sync((*os.File).Sync).CreateFileWith(path, func(file *os.File) error {
		_, err := file.Write(append(content, '\n'))
		// The recorder that is installed for all users runs under another account and must read this file. The
		// umask of the administrator could prevent this.
		return errors.Join(err, file.Chmod(0o644))
	})
}

func (rules Rules) IsManaged() bool { return rules.company.IsManaged }

// OnlyAdvises returns true if the company does not allow any repairs.
func (rules Rules) OnlyAdvises() bool { return rules.company.Level == LevelAdvise }

// Offers returns true if Deriba may offer the repair.
func (rules Rules) Offers(id ID) bool {
	isForbidden := slices.Contains(rules.Never, id) || slices.Contains(rules.company.Never, id)
	return !rules.OnlyAdvises() && !isForbidden
}

// AllowsAlone returns true if Deriba may run the repair automatically.
func (rules Rules) AllowsAlone(repair Repair, now time.Time) bool {
	if !repair.MayRunAlone || !rules.Offers(repair.ID) || rules.company.Level != LevelAlone || rules.IsPaused(now) {
		return false
	}
	if slices.Contains(rules.Alone, repair.ID) || slices.Contains(rules.company.Alone, repair.ID) {
		return true
	}
	if !repair.IsHarmless || slices.Contains(rules.NotAlone, repair.ID) {
		return false
	}
	if rules.HarmlessAlone != nil {
		return *rules.HarmlessAlone
	}
	return rules.company.IsManaged
}

func (rules Rules) IsPaused(now time.Time) bool { return now.Before(rules.PauseEnd()) }

// PauseEnd returns the later end of the two pauses that the user and the company set.
func (rules Rules) PauseEnd() time.Time {
	return time.Unix(max(rules.PausedUntilUnixSeconds, rules.company.PausedUntilUnixSeconds), 0)
}

// WithoutPause returns the rules as they apply after the pause.
func (rules Rules) WithoutPause() Rules {
	rules.PausedUntilUnixSeconds, rules.company.PausedUntilUnixSeconds = 0, 0
	return rules
}

// AsksAboutHarmless returns true until the user has responded to the question at the first start. Employees
// of a company are not asked.
func (rules Rules) AsksAboutHarmless() bool {
	return rules.HarmlessAlone == nil && !rules.company.IsManaged && rules.company.Level == LevelAlone
}

// AsksAboutAlone returns true if the user confirmed a repair often enough that Deriba should ask whether it
// may run automatically.
func (rules Rules) AsksAboutAlone(repair Repair, now time.Time) bool {
	isDecided := slices.Contains(rules.NotAlone, repair.ID) || rules.AllowsAlone(repair, now)
	mayAsk := repair.MayRunAlone && rules.company.Level == LevelAlone && !rules.IsPaused(now)
	return mayAsk && !isDecided && rules.Agreed[repair.ID] >= confirmedRepairsBeforeQuestion
}

// Agree counts a successful repair that the user confirmed.
func (rules *Rules) Agree(id ID) {
	if rules.Agreed == nil {
		rules.Agreed = map[ID]int{}
	}
	rules.Agreed[id]++
}

// DecideAlone stores the decision whether a repair may run automatically.
func (rules *Rules) DecideAlone(id ID, isAllowed bool) {
	isThis := func(other ID) bool { return other == id }
	rules.Alone = slices.DeleteFunc(rules.Alone, isThis)
	rules.NotAlone = slices.DeleteFunc(rules.NotAlone, isThis)
	if isAllowed {
		rules.Alone = append(rules.Alone, id)
		return
	}
	rules.NotAlone = append(rules.NotAlone, id)
}

// Forbid stores that Deriba must not offer a repair.
func (rules *Rules) Forbid(id ID) {
	if !slices.Contains(rules.Never, id) {
		rules.Never = append(rules.Never, id)
	}
}

// Permit reverses Forbid. The company can still forbid the repair.
func (rules *Rules) Permit(id ID) {
	rules.Never = slices.DeleteFunc(rules.Never, func(other ID) bool { return other == id })
}
