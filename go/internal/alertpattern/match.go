package alertpattern

// This file compares patterns with a history.

import "math"

// accepts returns true if value satisfies the comparison. Unknown values are NaN, which satisfy only ==U.
func (element patternElement) accepts(value float64) bool {
	isUnknown := math.IsNaN(value)
	if element.comparesUnknown {
		return isUnknown == (element.operator == operatorEqual)
	}
	if isUnknown {
		return false
	}
	switch element.operator {
	case operatorEqual:
		return value == element.threshold
	case operatorNotEqual:
		return value != element.threshold
	case operatorBelow:
		return value < element.threshold
	case operatorAtMost:
		return value <= element.threshold
	case operatorAbove:
		return value > element.threshold
	case operatorAtLeast:
		return value >= element.threshold
	}
	return false
}

// fitDecision is a cached result of fits.
type fitDecision byte

const (
	fitNotDecidedYet fitDecision = iota
	fitDoesNotFit
	fitFits
)

// patternMatcher searches a history for a match. It caches the results of fits, because the running time
// would otherwise be exponential in the number of wildcards.
type patternMatcher struct {
	elements []patternElement
	values   []float64
	// firstMatchingElement is 1 if the pattern starts with ==S, which does not match a value itself, otherwise
	// 0.
	firstMatchingElement int
	completeSinceStart   bool
	// earlierMinutesUnknown is true if elements may match the unknown minutes before the first value.
	earlierMinutesUnknown bool
	// decisions[elementIndex][valueIndex+1] contains the result of fits(elementIndex, valueIndex). The offset is
	// necessary because valueIndex is -1 for the position before the first value.
	decisions [][]fitDecision
}

// Matches returns true if the pattern matches the latest values of history.
func (pattern *Pattern) Matches(history History) bool {
	matcher := pattern.newMatcher(history, false)
	return matcher.fits(len(pattern.elements)-1, len(history.Values)-1)
}

// CouldMatchWithEarlierMinutes returns true if the pattern matches or could match with suitable values for
// the unknown minutes before history. If only this method returns true, the daemon neither raises nor clears
// the alert. For a history that is complete since the start, the result equals that of Matches.
func (pattern *Pattern) CouldMatchWithEarlierMinutes(history History) bool {
	matcher := pattern.newMatcher(history, !history.CompleteSinceStart)
	return matcher.fits(len(pattern.elements)-1, len(history.Values)-1)
}

func (pattern *Pattern) newMatcher(history History, earlierMinutesUnknown bool) *patternMatcher {
	firstMatchingElement := 0
	if pattern.elements[0].isStart {
		firstMatchingElement = 1
	}
	decisions := make([][]fitDecision, len(pattern.elements))
	for elementIndex := range decisions {
		decisions[elementIndex] = make([]fitDecision, len(history.Values)+1)
	}
	matcher := &patternMatcher{
		elements:              pattern.elements,
		values:                history.Values,
		firstMatchingElement:  firstMatchingElement,
		completeSinceStart:    history.CompleteSinceStart,
		earlierMinutesUnknown: earlierMinutesUnknown,
		decisions:             decisions,
	}
	return matcher
}

// fits returns true if a match of the elements up to elementIndex can end at valueIndex. A comparison matches
// one value, and *N* matches up to N values.
func (matcher *patternMatcher) fits(elementIndex int, valueIndex int) bool {
	if elementIndex < matcher.firstMatchingElement {
		return matcher.mayStartAfter(valueIndex)
	}
	if valueIndex == -1 && matcher.earlierMinutesUnknown {
		// The unknown minutes before the first value can match the remaining elements, unless the pattern starts
		// with ==S.
		return matcher.firstMatchingElement == 0
	}
	decision := matcher.decisions[elementIndex][valueIndex+1]
	if decision != fitNotDecidedYet {
		return decision == fitFits
	}
	elementFits := matcher.elementFits(elementIndex, valueIndex)
	if elementFits {
		matcher.decisions[elementIndex][valueIndex+1] = fitFits
	} else {
		matcher.decisions[elementIndex][valueIndex+1] = fitDoesNotFit
	}
	return elementFits
}

// mayStartAfter returns true if a match may start directly after valueIndex. A pattern with ==S must start
// before the first value, and the history must be complete since the start.
func (matcher *patternMatcher) mayStartAfter(valueIndex int) bool {
	if matcher.firstMatchingElement == 1 {
		return valueIndex == -1 && matcher.completeSinceStart
	}
	return true
}

// elementFits returns true if the element at elementIndex can end at valueIndex and the elements before it
// can end directly before it.
func (matcher *patternMatcher) elementFits(elementIndex int, valueIndex int) bool {
	element := matcher.elements[elementIndex]
	if element.wildcardMaximum == 0 {
		return valueIndex >= 0 && element.accepts(matcher.values[valueIndex]) && matcher.fits(elementIndex-1, valueIndex-1)
	}
	for skippedMinutes := 0; skippedMinutes <= element.wildcardMaximum && valueIndex-skippedMinutes >= -1; skippedMinutes++ {
		if matcher.fits(elementIndex-1, valueIndex-skippedMinutes) {
			return true
		}
	}
	return false
}
