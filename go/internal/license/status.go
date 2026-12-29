package license

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"deriba/internal/safefile"
)

type State string

const (
	// StateUnlimited is the state of a build without license checks.
	StateUnlimited State = "unlimited"
	// StateCompany is the state of a computer that is licensed by a company.
	StateCompany  State = "company"
	StateLicensed State = "licensed"
	StateTrial    State = "trial"
	StateExpired  State = "expired"
)

type Status struct {
	State State
	// TrialEnds is the end of the trial. It is zero if the trial has not begun.
	TrialEnds time.Time
	// Email is the address of the buyer. It is empty if the license cannot be read.
	Email string
}

// Files contains the paths of the license and trial files.
type Files struct {
	License string
	Trial   string
}

// timeOfTrial is the duration of the trial, in which all features are available without a license.
const timeOfTrial = 14 * 24 * time.Hour

// longestFile is the maximum file size in bytes. It is much larger than a license.
const longestFile = 1 << 16

// trial is the content of the trial file. It contains more than one start time only if the clock was set back
// to a time before the first one.
type trial struct {
	BeganUnixSeconds []int64 `json:"began_unix_seconds"`
}

// Status returns the license state for builds with license checks. If the license file exists but cannot be
// read or verified, the state is StateLicensed.
func (files Files) Status(publicKey ed25519.PublicKey, now time.Time) Status {
	content, err := safefile.Read(files.License, longestFile)
	if !errors.Is(err, os.ErrNotExist) {
		// Add stores only valid licenses. If the file is invalid, it must have been damaged later, and a paying
		// user must not lose access.
		license, _ := Parse(string(content), publicKey)
		return Status{State: StateLicensed, Email: license.Email}
	}
	began, hasBegun := files.readTrial().beginning(now)
	if !hasBegun {
		return Status{State: StateTrial}
	}
	status := Status{State: StateTrial, TrialEnds: began.Add(timeOfTrial)}
	if !now.Before(status.TrialEnds) {
		status.State = StateExpired
	}
	return status
}

// Add verifies a license and stores it.
func (files Files) Add(text string, publicKey ed25519.PublicKey) (License, error) {
	license, err := Parse(text, publicKey)
	if err != nil {
		return License{}, err
	}
	return license, write(files.License, text+"\n")
}

// firstSale is earlier than any possible trial. If the current time is before it, the clock is wrong, for
// example after the battery was empty. A trial that began at that time would expire as soon as the clock is
// corrected.
var firstSale = time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)

// BeginTrial stores the start of the trial unless it has already begun.
func (files Files) BeginTrial(now time.Time) error {
	present := files.readTrial()
	_, hasBegun := present.beginning(now)
	if hasBegun || now.Before(firstSale) {
		return nil
	}
	present.BeganUnixSeconds = append(present.BeganUnixSeconds, now.Unix())
	content, err := json.Marshal(present)
	if err != nil {
		return err
	}
	return write(files.Trial, string(content)+"\n")
}

// readTrial returns an empty trial if the file is missing or damaged.
func (files Files) readTrial() trial {
	var present trial
	content, err := safefile.Read(files.Trial, longestFile)
	if err != nil || json.Unmarshal(content, &present) != nil {
		return trial{}
	}
	return present
}

// beginning returns the latest start time that is not in the future. Therefore, a trial does not last longer
// if its start was stored while the clock was fast. It also does not end early if the clock is temporarily
// set back.
func (present trial) beginning(now time.Time) (began time.Time, hasBegun bool) {
	var latest int64
	for _, seconds := range present.BeganUnixSeconds {
		if seconds <= now.Unix() {
			latest = max(latest, seconds)
		}
	}
	return time.Unix(latest, 0), latest > 0
}

func write(path string, content string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return err
	}
	return safefile.Sync((*os.File).Sync).CreateFileWith(path, func(file *os.File) error {
		_, err := file.WriteString(content)
		// If Deriba is installed for all users, the recorder and all users must be able to read these files.
		return errors.Join(err, file.Chmod(0o644))
	})
}
