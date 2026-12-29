package card

import (
	"strings"
	"time"

	"deriba/internal/repair"
	"deriba/internal/textfmt"
)

func ButtonOf(id repair.ID) (label string, risk string) {
	words := wordsOfRepairs[id]
	return words.button, words.risk
}

// orderOf returns the button label of a repair for the middle of a sentence, such as "restart Wi-Fi".
func orderOf(id repair.ID) string {
	button := wordsOfRepairs[id].button
	return strings.ToLower(button[:1]) + button[1:]
}

// SentenceOfProhibition returns the rule of a repair that Deriba must not offer, such as "Deriba must never
// restart Wi-Fi."
func SentenceOfProhibition(id repair.ID) string {
	return "Deriba must never " + orderOf(id) + "."
}

// QuestionAboutAlone asks whether Deriba may always make this repair automatically.
func QuestionAboutAlone(id repair.ID) string {
	return "May Deriba " + orderOf(id) + " automatically in the future?"
}

// DayAndTime formats a time for a sentence, such as "Monday, 08:00". It adds the year if the
// date would otherwise be ambiguous.
func DayAndTime(moment time.Time, now time.Time) string {
	moment, now = moment.Local(), now.Local()
	switch {
	case moment.YearDay() == now.YearDay() && moment.Year() == now.Year():
		return moment.Format("15:04")
	case moment.After(now) && moment.Sub(now) < 7*24*time.Hour:
		return moment.Format("Monday, 15:04")
	}
	if moment.Year() != now.Year() && moment.Sub(now).Abs() > 300*24*time.Hour {
		return moment.Format("January 2, 2006, 15:04")
	}
	return moment.Format("January 2, 15:04")
}

// SentencesOfRules describes the rules of the user and of the company.
func SentencesOfRules(rules repair.Rules, now time.Time) []string {
	if rules.OnlyAdvises() {
		return []string{"Your company does not allow Deriba to make repairs. Deriba explains how you can solve problems yourself."}
	}
	var sentences, orders []string
	if rules.IsPaused(now) {
		sentences = append(sentences, SentenceOfPause(rules.PauseEnd(), now))
	}
	withoutPause := rules.WithoutPause()
	hasQuestion := false
	for _, entry := range repair.Table {
		switch {
		case !rules.Offers(entry.ID):
			sentences = append(sentences, SentenceOfProhibition(entry.ID))
		case withoutPause.AllowsAlone(entry, now):
			orders = append(orders, orderOf(entry.ID))
		default:
			hasQuestion = true
		}
	}
	if len(orders) > 0 {
		sentences = append(sentences, "Deriba may "+textfmt.JoinWithConjunction(orders, "and")+" automatically.")
	}
	switch {
	case hasQuestion && len(orders) > 0:
		sentences = append(sentences, "Deriba asks for your permission before all other repairs.")
	case hasQuestion:
		sentences = append(sentences, "Deriba asks for your permission before all repairs.")
	}
	return sentences
}

// SentenceAfterPause describes the state after the user ended their pause. A pause of the company continues.
func SentenceAfterPause(rules repair.Rules, now time.Time) string {
	if rules.IsPaused(now) {
		return "Your company paused automatic repairs until " + DayAndTime(rules.PauseEnd(), now) + "."
	}
	return "The pause of the automatic repairs has ended."
}

func SentenceOfPause(end time.Time, now time.Time) string {
	return "Deriba does not make automatic repairs until " + DayAndTime(end, now) + "."
}
