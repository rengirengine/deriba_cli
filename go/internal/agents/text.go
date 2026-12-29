package agents

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	// The server enforces the same limits, in characters.
	longestText     = 4000
	longestAnswer   = 8000
	longestProposal = 4000
)

// secret matches common formats of keys and tokens. It does not detect passwords in sentences.
var secret = regexp.MustCompile(strings.Join([]string{
	`-----BEGIN [A-Z ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`,
	`\bsk-[A-Za-z0-9_-]{16,}`,                                   // Anthropic, OpenAI
	`\b(?:gh[pousr]|glpat|github_pat)[_-][A-Za-z0-9_-]{16,}`,    // GitHub, GitLab
	`\bxox[a-z]-[A-Za-z0-9-]{10,}`,                              // Slack
	`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`,                             // Amazon
	`\bAIza[A-Za-z0-9_-]{30,}`,                                  // Google
	`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`, // JSON Web Token
}, "|"))

// clean prepares a text for display. It removes recognizable secrets, terminal control characters and
// invisible characters, because the user must see the complete text before approving it.
func clean(text string, longest int) string {
	text = secret.ReplaceAllString(plain(text), "[secret]")
	characters := []rune(text)
	if len(characters) <= longest {
		return text
	}
	return string(characters[:longest-1]) + "…"
}

// plain removes all invisible characters except line breaks.
func plain(text string) string {
	text = strings.Map(func(character rune) rune {
		switch {
		case character == '\n':
			return character
		case character == '\t':
			return ' '
		case !unicode.IsGraphic(character) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, character) || unicode.Is(unicode.Variation_Selector, character):
			return -1
		}
		return character
	}, strings.ToValidUTF8(text, "?"))
	return strings.TrimSpace(text)
}
