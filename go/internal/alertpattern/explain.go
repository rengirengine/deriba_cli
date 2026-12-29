package alertpattern

// This file contains Explain, which describes a pattern in English.

import (
	"fmt"
	"slices"
	"strconv"

	"deriba/internal/textfmt"
)

// formatNumber uses the fewest digits from which strconv.ParseFloat returns the same number.
func formatNumber(number float64) string {
	return strconv.FormatFloat(number, 'f', -1, 64)
}

// Explain describes the minutes that the pattern matches, for example "The pattern matches if the packet loss
// is higher than 10% in the latest minute."
func (pattern *Pattern) Explain() string {
	if slices.ContainsFunc(pattern.elements, pattern.requiresUnknownLoss) {
		return "The pattern never matches, because Deriba does not evaluate minutes with an unknown packet loss."
	}
	elements := pattern.elements
	beginsWithMeasurements := elements[0].isStart
	if beginsWithMeasurements {
		elements = elements[1:]
	}
	runs := runsOf(elements)
	// Parse requires at least one comparison, so a single run cannot be a wildcard.
	if len(runs) == 1 {
		return fmt.Sprintf("The pattern matches if %s in %s.",
			runs[0].element.condition(pattern.Kind), describeMinutes(runs[0].count, beginsWithMeasurements))
	}
	var phrases []string
	for _, run := range runs {
		phrases = append(phrases, run.describe(pattern.Kind))
	}
	minutes := "the latest minutes"
	if beginsWithMeasurements {
		minutes = "all minutes since the beginning of the measurements"
	}
	return fmt.Sprintf("The pattern matches if %s are, in chronological order, %s.", minutes, textfmt.JoinWithConjunction(phrases, "and"))
}

// requiresUnknownLoss returns true for the element ==U of a loss pattern. The recorder does not evaluate
// minutes with an unknown packet loss.
func (pattern *Pattern) requiresUnknownLoss(element patternElement) bool {
	return pattern.Kind == KindPacketLossPercent && element.comparesUnknown && element.operator == operatorEqual
}

func describeMinutes(count int, beginsWithMeasurements bool) string {
	switch {
	case beginsWithMeasurements && count == 1:
		return "the first minute of the measurements"
	case beginsWithMeasurements:
		return fmt.Sprintf("all of the first %d minutes of the measurements", count)
	case count == 1:
		return "the latest minute"
	}
	return fmt.Sprintf("all of the latest %d minutes", count)
}

// condition returns a clause such as "the packet loss is higher than 5%".
func (element patternElement) condition(kind Kind) string {
	switch {
	case element.comparesUnknown && kind == KindPacketLossPercent:
		return "the packet loss is known"
	case element.comparesUnknown && element.operator == operatorEqual:
		return "all pings were lost"
	case element.comparesUnknown:
		return "the target responded to at least one ping"
	}
	return "the " + kind.quantity() + " is " + element.comparison(kind)
}

func (kind Kind) quantity() string {
	if kind == KindMedianRoundTripTimeMilliseconds {
		return "median round-trip time"
	}
	return "packet loss"
}

// comparison returns a phrase such as "higher than 5%" or "at least 100 ms".
func (element patternElement) comparison(kind Kind) string {
	higher, lower, unit := "higher", "lower", "%"
	if kind == KindMedianRoundTripTimeMilliseconds {
		higher, lower, unit = "longer", "shorter", " ms"
	}
	threshold := formatNumber(element.threshold) + unit
	switch element.operator {
	case operatorEqual:
		return "exactly " + threshold
	case operatorNotEqual:
		return "different from " + threshold
	case operatorBelow:
		return lower + " than " + threshold
	case operatorAtMost:
		return "at most " + threshold
	case operatorAbove:
		return higher + " than " + threshold
	case operatorAtLeast:
		return "at least " + threshold
	}
	// Parse does not accept other operators.
	return string(element.operator) + " " + threshold
}

// elementRun is a sequence of equal elements. Explain writes their description once, with the count.
type elementRun struct {
	element patternElement
	count   int
}

// runsOf groups consecutive equal elements. Each wildcard is a separate run.
func runsOf(elements []patternElement) []elementRun {
	var runs []elementRun
	for _, element := range elements {
		lastRunIndex := len(runs) - 1
		continuesLastRun := lastRunIndex >= 0 && element.wildcardMaximum == 0 && runs[lastRunIndex].element == element
		if continuesLastRun {
			runs[lastRunIndex].count++
			continue
		}
		runs = append(runs, elementRun{element: element, count: 1})
	}
	return runs
}

// describe returns a phrase such as "3 minutes with a packet loss higher than 5%".
func (run elementRun) describe(kind Kind) string {
	element := run.element
	if element.wildcardMaximum > 0 {
		return "up to " + textfmt.Count(element.wildcardMaximum, "minute") + " with any value"
	}
	minutes := "a minute"
	if run.count > 1 {
		minutes = fmt.Sprintf("%d minutes", run.count)
	}
	switch {
	case element.comparesUnknown && kind == KindPacketLossPercent:
		return minutes + " with a known packet loss"
	case element.comparesUnknown:
		return minutes + " in which " + element.condition(kind)
	}
	preposition := " of "
	if element.operator == operatorBelow || element.operator == operatorAbove || element.operator == operatorNotEqual {
		preposition = " "
	}
	return minutes + " with a " + kind.quantity() + preposition + element.comparison(kind)
}
