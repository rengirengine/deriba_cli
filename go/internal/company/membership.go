package company

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"deriba/internal/repair"
	"deriba/internal/safefile"
)

// Membership contains the token that a computer receives when it joins a company. Only the account of the
// recorder can read the file.
type Membership struct {
	Server  string `json:"server"`
	Token   string `json:"token"`
	Company string `json:"company"`
	// Salt is a random value that is never sent to the server. It prevents the server from deriving times from
	// the keys of problems.
	Salt string `json:"salt"`
	// Link is a digest of the link that was used to join. If the profile contains another link, the computer
	// joins again with that link.
	Link string `json:"link"`
}

// KeyOf returns an identifier for an event that does not reveal the time of the event.
func (membership Membership) KeyOf(moment time.Time) string {
	return membership.nameOf(strconv.FormatInt(moment.Unix()/60, 10))
}

// NameOf returns an identifier for the record of a repair. The record ID itself contains the time.
func (membership Membership) NameOf(record repair.Record) string {
	return membership.nameOf(record.ID)
}

// Connection returns an identifier for the connection to this server through this link. A server cannot forge
// it, because it depends on the salt. After `deriba disconnect`, a new connection has another identifier.
func (membership Membership) Connection() string {
	return membership.nameOf(membership.Server + "\n" + membership.Link)
}

func (membership Membership) nameOf(text string) string {
	digest := hmac.New(sha256.New, []byte(membership.Salt))
	digest.Write([]byte(text))
	return hex.EncodeToString(digest.Sum(nil)[:12])
}

// State contains the data that the computer keeps between two contacts. All users of the computer can read
// it, because the rules also apply to their repairs.
type State struct {
	Company string `json:"company"`
	// Service is Reply.Service.
	Service string `json:"service"`
	// Connection is Membership.Connection. Unlike the name of the company, the server cannot choose it.
	Connection string             `json:"connection"`
	Rules      repair.ServerRules `json:"rules"`
	// WantsDetails is the value from the latest response. It is false if the computer is not in an office of the
	// company.
	WantsDetails bool `json:"wants_details"`
	// JoinedUnixSeconds is the time at which the computer joined this company. Repairs that a company ordered
	// before this time belong to another company. A new link of the same company does not change it.
	JoinedUnixSeconds int64 `json:"joined_unix_seconds"`
	// OfficeSinceUnixSeconds is the time of the first contact from the current office. Earlier data is private.
	OfficeSinceUnixSeconds int64 `json:"office_since_unix_seconds"`
	// Addresses contains the latest IP addresses of the server. The computer needs them to contact the company
	// while DNS is not working.
	Addresses                []string `json:"addresses"`
	LastContactUnixSeconds   int64    `json:"last_contact_unix_seconds"`
	RepairsUntilUnixSeconds  int64    `json:"repairs_until_unix_seconds"`
	ProblemsUntilUnixSeconds int64    `json:"problems_until_unix_seconds"`
	MinutesUntilUnixSeconds  int64    `json:"minutes_until_unix_seconds"`
	// RefusedLink is a digest of the link after the company removed the computer. The computer does not join
	// again with this link.
	RefusedLink string `json:"refused_link"`

	// IsDamaged is true if the file could not be read. The rules are then unknown.
	IsDamaged bool `json:"-"`
}

// Learn returns the state after a contact. The location is known only at the time of a contact, so the time
// between two contacts counts as office time only if both came from an office. mayHaveMoved is true if the
// computer could have been in another location in between.
func (state State) Learn(reply Reply, now time.Time, mayHaveMoved bool) State {
	if !state.WantsDetails || !reply.WantsDetails || mayHaveMoved {
		state.OfficeSinceUnixSeconds = now.Unix()
	}
	state.Company, state.Service = reply.Company, reply.Service
	state.Rules, state.WantsDetails = reply.ServerRules, reply.WantsDetails
	state.LastContactUnixSeconds, state.IsDamaged = now.Unix(), false
	return state
}

// IsPrivate returns true if the company must not receive data about this time.
func (state State) IsPrivate(moment time.Time) bool {
	return !state.WantsDetails || moment.Unix() < state.OfficeSinceUnixSeconds
}

// Ordered returns true if this company ordered the repair. The company cannot undo repairs of the user, of
// another company or automatic repairs of Deriba.
func (state State) Ordered(record repair.Record) bool {
	return record.Origin == repair.OriginCompany && record.StartedUnixSeconds >= state.JoinedUnixSeconds
}

// Limit adds the rules of the server to those of the profile. After the company removed the computer, the
// latest rules remain in effect as long as the profile is installed. Only an administrator can remove the
// profile.
func (state State) Limit(profile repair.CompanyRules) repair.CompanyRules {
	if state.IsDamaged {
		return profile.With(repair.ServerRules{Level: repair.LevelAdvise})
	}
	isRemoved := state.RefusedLink != "" && state.RefusedLink == DigestOfLink(profile.Link)
	if state.Company == "" && !isRemoved {
		return profile
	}
	return profile.With(state.Rules)
}

// ErrNoMember is returned if the computer is not connected to a company.
var ErrNoMember = errors.New("this computer is not connected to a company")

// ParseLink returns the server and the code from a link such as https://example.com/join/CODE.
func ParseLink(link string) (server string, code string, err error) {
	parsed, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return "", "", errors.New("the link is not a web address. Copy the whole link, which has the form https://example.com/join/CODE")
	}
	path, code, hasCode := strings.Cut(parsed.Path, "/join/")
	isPlain := parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == ""
	if !hasCode || path != "" || code == "" || strings.Contains(code, "/") || parsed.Host == "" || !isPlain {
		return "", "", errors.New("the link must have the form https://example.com/join/CODE. Administrators of your company find the link in the dashboard, in Settings under Add Macs")
	}
	isSafe := parsed.Scheme == "https" || parsed.Scheme == "http" && isThisComputer(parsed.Hostname())
	if !isSafe {
		return "", "", errors.New("the link must begin with https://")
	}
	return parsed.Scheme + "://" + parsed.Host, code, nil
}

// isThisComputer allows http for a server that runs locally during development.
func isThisComputer(host string) bool {
	address := net.ParseIP(host)
	return host == "localhost" || address != nil && address.IsLoopback()
}

// DigestOfLink returns a digest with which the computer recognizes a link without storing its code.
func DigestOfLink(link string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(link)))
	return hex.EncodeToString(sum[:])
}

func ReadMembership(path string) (Membership, error) {
	var membership Membership
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return membership, ErrNoMember
	}
	if err != nil {
		return membership, err
	}
	err = json.Unmarshal(content, &membership)
	if err != nil || membership.Server == "" || membership.Token == "" {
		// Do not include the error of the JSON package, which can contain a part of the token.
		return Membership{}, fmt.Errorf("the file %s with the connection to your company is damaged. Connect this computer again with `deriba connect LINK`", path)
	}
	return membership, nil
}

// ToOwner changes the owner of a new file to the account that reads it. It is nil if the current account owns
// the file. It runs before the file is renamed to its final path, so that the file cannot be replaced with a
// link in between.
type ToOwner func(file *os.File) error

func (toOwner ToOwner) give(file *os.File) error {
	if toOwner == nil {
		return nil
	}
	return toOwner(file)
}

// Write creates a file that only its owner can read.
func (membership Membership) Write(path string, toOwner ToOwner) error {
	content, err := json.MarshalIndent(membership, "", "  ")
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return err
	}
	// os.CreateTemp creates the file with the mode 0600.
	file, err := os.CreateTemp(filepath.Dir(path), "company-*.unfinished")
	if err != nil {
		return err
	}
	_, err = file.Write(append(content, '\n'))
	err = errors.Join(err, toOwner.give(file), file.Sync(), file.Close())
	if err == nil {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

// ReadState returns an empty state if the file is missing. If the file is damaged, IsDamaged is true until
// the next contact.
func ReadState(path string) State {
	var state State
	content, err := safefile.Read(path, longestState)
	if errors.Is(err, os.ErrNotExist) {
		return State{}
	}
	if err != nil || json.Unmarshal(content, &state) != nil {
		return State{IsDamaged: true}
	}
	return state
}

// longestState is the size limit in bytes. Normal files are much smaller.
const longestState = 1 << 20

func (state State) Write(path string, toOwner ToOwner) error {
	content, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(path), 0o755) //nolint:gosec // The other users may read the rules.
	if err != nil {
		return err
	}
	return safefile.Sync((*os.File).Sync).CreateFileWith(path, func(file *os.File) error {
		_, err := file.Write(append(content, '\n'))
		// The umask of an administrator could otherwise prevent other users from reading the file.
		return errors.Join(err, file.Chmod(0o644), toOwner.give(file))
	})
}
