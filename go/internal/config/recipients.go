package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"deriba/internal/suggest"
)

// Recipient is an entry of an alert's `to` or a target's `alertee`.
type Recipient struct {
	Kind         RecipientKind
	EmailAddress string // set for RecipientEmail
	ProgramPath  string // set for RecipientProgram, always absolute
}

type RecipientKind string

const (
	// RecipientDesktopNotification is written `notification`. It uses Notification Center on macOS and
	// notify-send on Linux.
	RecipientDesktopNotification RecipientKind = "desktop_notification"
	// RecipientEmail is written as an address, such as ops@example.org.
	RecipientEmail RecipientKind = "email"
	// RecipientProgram is written `|/path/to/program`. The program receives SmokePing's arguments: alert name,
	// target, loss history, round-trip time history and host. For edge-triggered alerts, a further argument is 1
	// when the alert is raised and 0 when it is cleared.
	RecipientProgram RecipientKind = "program"
)

// String returns the recipient in configuration syntax.
func (recipient Recipient) String() string {
	switch recipient.Kind {
	case RecipientEmail:
		return recipient.EmailAddress
	case RecipientProgram:
		return "|" + recipient.ProgramPath
	}
	return "notification"
}

// parseRecipients reads a comma-separated list. Blank text results in an empty list.
func parseRecipients(text string) ([]Recipient, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var recipients []Recipient
	for field := range strings.SplitSeq(text, ",") {
		item := strings.TrimSpace(field)
		switch {
		case item == "":
			return nil, errors.New("one of the recipients is empty. Remove the superfluous comma")
		case item == "notification":
			recipients = append(recipients, Recipient{Kind: RecipientDesktopNotification})
		case strings.HasPrefix(item, "|"):
			path := strings.TrimSpace(strings.TrimPrefix(item, "|"))
			if !filepath.IsAbs(path) {
				return nil, fmt.Errorf("the recipient %q requires the full path of the program, as in |/usr/local/bin/page-me", item)
			}
			recipients = append(recipients, Recipient{Kind: RecipientProgram, ProgramPath: path})
		case looksLikeEmailAddress(item):
			recipients = append(recipients, Recipient{Kind: RecipientEmail, EmailAddress: item})
		default:
			return nil, fmt.Errorf("%q is not a recipient%s. Write notification to receive desktop notifications, an e-mail address, "+
				"or | with the full path of a program", item, suggest.DidYouMean(item, []string{"notification"}))
		}
	}
	return recipients, nil
}

// looksLikeEmailAddress is a rough check. It does not validate the address completely.
func looksLikeEmailAddress(text string) bool {
	atSignIndex := strings.LastIndex(text, "@")
	return atSignIndex > 0 && atSignIndex < len(text)-1 && !strings.ContainsAny(text, " \t<>,;")
}

// DefaultSendmailProgram applies if *** General *** does not set sendmail.
const DefaultSendmailProgram = "/usr/sbin/sendmail"

// CheckProgramCanRun returns nil if path is an executable file, or else the reason why it cannot run.
func CheckProgramCanRun(path string) error {
	information, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("it does not exist")
	}
	if err != nil {
		return err
	}
	if information.IsDir() {
		return errors.New("it is a directory")
	}
	if information.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("it is not executable. Run `chmod +x %s`", path)
	}
	return nil
}

// checkRecipientPrograms warns about programs that cannot run. These are not errors, because the programs may
// be installed later. It also stores the position of the first email recipient for checkSendmailProgram.
func (builder *configurationBuilder) checkRecipientPrograms(recipients []Recipient, position Position) {
	for _, recipient := range recipients {
		switch recipient.Kind {
		case RecipientProgram:
			err := CheckProgramCanRun(recipient.ProgramPath)
			if err != nil {
				builder.warn(position, "Deriba cannot start the program %s for alerts, because %v", recipient.ProgramPath, err)
			}
		case RecipientEmail:
			if builder.firstEmailRecipientPosition == nil {
				emailPosition := position
				builder.firstEmailRecipientPosition = &emailPosition
			}
		}
	}
}

// checkSendmailProgram warns if an alert has an email recipient but the sendmail program cannot run.
func (builder *configurationBuilder) checkSendmailProgram() {
	if builder.firstEmailRecipientPosition == nil {
		return
	}
	program := builder.configuration.General.SendmailProgram
	if program == "" {
		program = DefaultSendmailProgram
	}
	err := CheckProgramCanRun(program)
	if err != nil {
		builder.warn(*builder.firstEmailRecipientPosition, "Deriba cannot send alert e-mails with the program %s, because %v. "+
			"Set sendmail in *** General *** to the full path of a program that sends e-mails, such as msmtp", program, err)
	}
}
