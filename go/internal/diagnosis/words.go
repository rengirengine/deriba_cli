package diagnosis

// This file contains the phrases that describe the targets.

import (
	"fmt"
	"strings"

	"deriba/internal/textfmt"
)

// maximumNamedTargets is the number of targets above which sentences state their number instead of their
// names.
const maximumNamedTargets = 3

// nameTargets returns the identifiers of up to three targets, or their number and location, such as "5
// targets on the internet".
func nameTargets(readings []Reading, place string) string {
	if len(readings) > maximumNamedTargets {
		return strings.TrimSpace(textfmt.Count(len(readings), "target") + " " + place)
	}
	identifiers := make([]string, 0, len(readings))
	for _, reading := range readings {
		identifiers = append(identifiers, reading.TargetIdentifier)
	}
	return textfmt.JoinWithConjunction(identifiers, "and")
}

// describeReading returns a phrase such as "loses 33% of the pings".
func describeReading(reading Reading) string {
	switch reading.State() {
	case StateDown:
		return "is not responding"
	case StateLossy, StateUnknown:
		return fmt.Sprintf("loses %.0f%% of the pings", reading.LossPercent)
	case StateSlow:
		return fmt.Sprintf("responds slowly (%s ms instead of the usual %s ms)",
			textfmt.Milliseconds(reading.MedianMilliseconds), textfmt.Milliseconds(reading.UsualMedianMilliseconds))
	}
	return "responds normally"
}

// describeStatesWithNumbers includes the measured values if there is one target.
func describeStatesWithNumbers(readings []Reading) string {
	if len(readings) == 1 {
		return describeReading(readings[0])
	}
	return describeStates(readings)
}

// describeStates returns a phrase without measured values, in the singular for one target and in the plural
// for several.
func describeStates(readings []Reading) string {
	down, lossy, slow := 0, 0, 0
	for _, reading := range readings {
		switch reading.State() {
		case StateDown:
			down++
		case StateLossy:
			lossy++
		case StateSlow:
			slow++
		}
	}
	isSingular := len(readings) == 1
	switch {
	case down == len(readings):
		return pick(isSingular, "is not responding", "are not responding")
	case slow == len(readings):
		return pick(isSingular, "responds slowly", "respond slowly")
	case lossy == len(readings):
		return pick(isSingular, "loses pings", "lose pings")
	case down > 0:
		return "are not responding, respond slowly or lose pings"
	}
	return "respond slowly or lose pings"
}

func pick(isFirst bool, first string, second string) string {
	if isFirst {
		return first
	}
	return second
}

// capitalize converts the first letter to uppercase. The text must begin with an ASCII character.
func capitalize(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
