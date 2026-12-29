package assistant

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"deriba/internal/card"
	"deriba/internal/repair"
)

// ReadWords recognizes simple commands without a language model, so that they are available offline. It
// returns false for all other texts.
func ReadWords(text string, now time.Time) (Choice, bool) {
	words := strings.ToLower(strings.Trim(strings.TrimSpace(text), ".!? "))
	choice := Choice{Source: SourceWords}
	switch words {
	case "undo", "undo it", "undo that", "take it back":
		choice.Action = ActionUndo
	case "fix", "fix it", "fix my internet", "repair", "repair it":
		choice.Action = ActionRepair
	case "continue", "end the pause", "go on":
		choice.Action = ActionContinue
	case "rules", "what did i allow", "what may you do", "what is allowed":
		choice.Action = ActionRules
	case "report", "write a report", "report for my provider":
		choice.Action = ActionReport
	default:
		return readLongerOrder(words, now, choice)
	}
	return choice, true
}

var (
	pauseOrder = regexp.MustCompile(`^pause(?: (?:all )?repairs)?(?: (until|for) (.+))?$`)
	neverOrder = regexp.MustCompile(`^(?:deriba must )?never ((?:touch|change|restart|disconnect|turn off|use) )?(.+)$`)
	allowOrder = regexp.MustCompile(`^allow (.+?)(?: again)?$`)
	duration   = regexp.MustCompile(`^(\d{1,3}|an?|one) (minute|hour|day|week)s?$`)
	clock      = regexp.MustCompile(`^(\d{1,2})(?::(\d{2}))?(?: ?(am|pm))?$`)
)

// standardPause is the length of a pause if the user does not specify one.
const standardPause = 24 * time.Hour

func readLongerOrder(words string, now time.Time, choice Choice) (Choice, bool) {
	if match := neverOrder.FindStringSubmatch(words); match != nil {
		id, isKnown := repairWithLabel(match[1] + match[2])
		if !isKnown && match[1] != "" {
			id, isKnown = repairWithName(match[2])
		}
		choice.Action, choice.Repair = ActionNever, id
		return choice, isKnown
	}
	if match := allowOrder.FindStringSubmatch(words); match != nil {
		id, isKnown := repairWithName(match[1])
		choice.Action, choice.Repair = ActionOffer, id
		return choice, isKnown
	}
	match := pauseOrder.FindStringSubmatch(words)
	if match == nil {
		return Choice{}, false
	}
	until, isKnown := now.Add(standardPause), true
	switch match[1] {
	case "until":
		until, isKnown = readEnd(match[2], now)
	case "for":
		until, isKnown = readDuration(match[2], now)
	}
	if latest := now.Add(longestPause); until.After(latest) {
		until = latest
	}
	choice.Action, choice.Until = ActionPause, until.Format(timeLayout)
	return choice, isKnown
}

// namesOfRepairs contains the names that stand for the repairs in an order such as "never touch the VPN".
// OrderToAllow uses the first name. An LLM can prohibit each repair, so each repair requires a name with which
// the user can allow it again without an LLM.
var namesOfRepairs = map[repair.ID][]string{
	repair.OpenSignInPage:   {"the sign-in page"},
	repair.TurnOnWiFi:       {"turning on Wi-Fi"},
	repair.TurnOffProxy:     {"the proxy"},
	repair.RenewAddress:     {"a new IP address", "IP address"},
	repair.RestartWiFi:      {"Wi-Fi"},
	repair.DisconnectVPN:    {"the VPN"},
	repair.ClearNameCache:   {"the DNS cache"},
	repair.ChangeNameServer: {"the DNS server", "DNS servers", "DNS"},
	repair.TurnOffIPv6:      {"IPv6"},
}

// OrderToAllow returns the order that ends the prohibition of a repair.
func OrderToAllow(id repair.ID) string {
	return "allow " + namesOfRepairs[id][0] + " again"
}

func repairWithName(name string) (repair.ID, bool) {
	for id, names := range namesOfRepairs {
		if slices.ContainsFunc(names, func(other string) bool { return isSameName(name, other) }) {
			return id, true
		}
	}
	return "", false
}

// repairWithLabel finds the repair of a button such as "Turn on Wi-Fi". The list of the rules contains these
// labels, for example in "Deriba must never turn on Wi-Fi."
func repairWithLabel(text string) (repair.ID, bool) {
	for id := range namesOfRepairs {
		label, _ := card.ButtonOf(id)
		if isSameName(text, label) {
			return id, true
		}
	}
	return "", false
}

var articles = regexp.MustCompile(`\b(?:the|my|an?) `)

// isSameName ignores articles, hyphens and the case, so that "my wifi" is the same as "Wi-Fi".
func isSameName(one string, other string) bool {
	normalized := func(name string) string {
		name = articles.ReplaceAllString(strings.ToLower(name), "")
		return strings.NewReplacer("wi-fi", "wifi", "sign-in", "sign in").Replace(name)
	}
	return normalized(one) == normalized(other)
}

func readDuration(words string, now time.Time) (time.Time, bool) {
	match := duration.FindStringSubmatch(words)
	if match == nil {
		return now, false
	}
	count, err := strconv.Atoi(match[1])
	if err != nil {
		count = 1
	}
	switch match[2] {
	case "minute":
		return now.Add(time.Duration(count) * time.Minute), true
	case "hour":
		return now.Add(time.Duration(count) * time.Hour), true
	case "week":
		count *= 7
	}
	return now.AddDate(0, 0, count), true
}

// morning is the hour at which a pause ends if the user specifies only a day.
const morning = 8

func readEnd(words string, now time.Time) (time.Time, bool) {
	atMorning := func(days int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+days, morning, 0, 0, 0, now.Location())
	}
	if words == "tomorrow" {
		return atMorning(1), true
	}
	for days := 1; days <= 7; days++ {
		if strings.EqualFold(words, atMorning(days).Weekday().String()) {
			return atMorning(days), true
		}
	}
	match := clock.FindStringSubmatch(words)
	if match == nil {
		return now, false
	}
	hour, _ := strconv.Atoi(match[1])
	minute, _ := strconv.Atoi(match[2])
	switch {
	case match[3] == "pm" && hour < 12:
		hour += 12
	case match[3] == "am" && hour == 12:
		hour = 0
	}
	if hour > 23 || minute > 59 {
		return now, false
	}
	until := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !until.After(now) {
		until = until.AddDate(0, 0, 1)
	}
	return until, true
}
