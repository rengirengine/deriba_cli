// Package alertpattern parses SmokePing's alert patterns and matches them
// against the recent minutes of a target.
//
// Alert patterns are comma-separated lists of elements. The elements are
// compared in order with the most recent minutes of one target. The last
// element is compared with the latest minute.
//
//	>0%,*12*,>0%,*12*,>0%    loss in three minutes, with gaps of at most 12 minutes
//	<10,<10,>100             median rtt rose from below 10 ms to above 100 ms
//
// Patterns consist of comparisons, wildcards and the start marker ==S.
//
//	<X  <=X  >X  >=X  ==X  !=X   a value compared with X (percent for loss, milliseconds for rtt)
//	==U  !=U                     an unknown or a known value, respectively
//	*N*                          up to N minutes with any value
//	==S                          the start of measuring (allowed only as the first element)
package alertpattern

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Kind is the type of an alert: the packet loss of a minute in percent or its median round-trip time in
// milliseconds. The values equal the words in the configuration.
type Kind string

const (
	KindPacketLossPercent               Kind = "loss"
	KindMedianRoundTripTimeMilliseconds Kind = "rtt"
)

func ParseKind(text string) (Kind, error) {
	kind := Kind(text)
	if kind != KindPacketLossPercent && kind != KindMedianRoundTripTimeMilliseconds {
		return "", fmt.Errorf("the alert type %q is not valid. Write loss or rtt", text)
	}
	return kind, nil
}

type comparisonOperator string

const (
	operatorEqual    comparisonOperator = "=="
	operatorNotEqual comparisonOperator = "!="
	operatorBelow    comparisonOperator = "<"
	operatorAtMost   comparisonOperator = "<="
	operatorAbove    comparisonOperator = ">"
	operatorAtLeast  comparisonOperator = ">="
)

// operatorsLongestFirst returns "<=" before "<", so that parseElement does not parse "<=5" as "<" followed by
// "=5".
func operatorsLongestFirst() []comparisonOperator {
	return []comparisonOperator{operatorEqual, operatorNotEqual, operatorAtMost, operatorAtLeast, operatorBelow, operatorAbove}
}

const maximumWildcardMinutes = 10000

type patternElement struct {
	// operator is empty for wildcards and ==S.
	operator comparisonOperator
	// threshold is in percent for loss patterns and in milliseconds for rtt patterns.
	threshold float64
	// comparesUnknown is true for ==U and !=U.
	comparesUnknown bool
	// isStart is true for ==S.
	isStart bool
	// wildcardMaximum is the N of a *N* wildcard, otherwise 0.
	wildcardMaximum int
}

type Pattern struct {
	Kind     Kind
	Source   string
	elements []patternElement
}

// History contains the recent values of one target, oldest first. The unit depends on the Kind of the
// pattern. Unknown values are NaN.
type History struct {
	Values []float64
	// CompleteSinceStart is true if Values begins with the first measured minute. Patterns with ==S match only
	// in this case. Otherwise, the minutes before Values are unknown, for example after the computer slept (see
	// CouldMatchWithEarlierMinutes).
	CompleteSinceStart bool
}

func Parse(kind Kind, text string) (*Pattern, error) {
	_, err := ParseKind(string(kind))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("the pattern is empty. Write a condition such as %s", kind.examplePattern())
	}
	pattern := &Pattern{Kind: kind, Source: text}
	for partIndex, writtenPart := range strings.Split(text, ",") {
		part := strings.TrimSpace(writtenPart)
		if part == "" {
			return nil, fmt.Errorf("element %d of the pattern %q is empty. Remove the superfluous comma", partIndex+1, text)
		}
		element, err := parseElement(kind, part)
		if err != nil {
			return nil, err
		}
		if element.isStart && partIndex != 0 {
			return nil, errors.New("==S, which stands for the beginning of the measurements, must be the first element of the pattern")
		}
		pattern.elements = append(pattern.elements, element)
	}
	if pattern.comparisonCount() == 0 {
		return nil, fmt.Errorf("the pattern %q requires at least one condition such as %s", text, kind.examplePattern())
	}
	return pattern, nil
}

func (kind Kind) examplePattern() string {
	if kind == KindMedianRoundTripTimeMilliseconds {
		return ">100"
	}
	return ">10%"
}

// comparisonCount returns the number of elements that are neither wildcards nor ==S.
func (pattern *Pattern) comparisonCount() int {
	count := 0
	for _, element := range pattern.elements {
		if element.wildcardMaximum == 0 && !element.isStart {
			count++
		}
	}
	return count
}

// parseElement parses a wildcard or an operator followed by a number, U or S.
func parseElement(kind Kind, part string) (patternElement, error) {
	isWildcard := strings.HasPrefix(part, "*") && strings.HasSuffix(part, "*") && len(part) >= 3
	if isWildcard {
		return parseWildcard(part)
	}
	for _, operator := range operatorsLongestFirst() {
		if strings.HasPrefix(part, string(operator)) {
			return parseComparison(kind, part, operator)
		}
	}
	return patternElement{}, fmt.Errorf("the pattern element %q is not valid. Write a condition such as %s, a wildcard such as *12* for "+
		"up to 12 minutes with any value, or ==S for the beginning of the measurements", part, kind.examplePattern())
}

func parseWildcard(part string) (patternElement, error) {
	maximum, err := strconv.Atoi(part[1 : len(part)-1])
	if err != nil || maximum < 1 || maximum > maximumWildcardMinutes {
		return patternElement{}, fmt.Errorf("the wildcard %q is not valid. Write a number of minutes from 1 to %d between the asterisks, as in *12*",
			part, maximumWildcardMinutes)
	}
	return patternElement{wildcardMaximum: maximum}, nil
}

func parseComparison(kind Kind, part string, operator comparisonOperator) (patternElement, error) {
	operand := strings.TrimSpace(part[len(operator):])
	switch operand {
	case "S":
		if operator != operatorEqual {
			return patternElement{}, fmt.Errorf("the pattern element %q is not valid. Write ==S for the beginning of the measurements", part)
		}
		return patternElement{isStart: true}, nil
	case "U":
		if operator != operatorEqual && operator != operatorNotEqual {
			return patternElement{}, fmt.Errorf("the pattern element %q is not valid. Write ==U or !=U, because U stands for an unknown value", part)
		}
		return patternElement{operator: operator, comparesUnknown: true}, nil
	}
	hasPercentSign := strings.HasSuffix(operand, "%")
	number := strings.TrimSuffix(operand, "%")
	threshold, err := strconv.ParseFloat(number, 64)
	if err != nil || math.IsNaN(threshold) || math.IsInf(threshold, 0) {
		return patternElement{}, fmt.Errorf("the pattern element %q is not valid. Write a number after %s, as in %s", part, operator, kind.examplePattern())
	}
	if kind == KindPacketLossPercent && !hasPercentSign {
		return patternElement{}, fmt.Errorf("the pattern element %q requires a percent sign, because it refers to the packet loss. Write %s%s%%",
			part, operator, number)
	}
	if kind == KindMedianRoundTripTimeMilliseconds && hasPercentSign {
		return patternElement{}, fmt.Errorf("the pattern element %q must not have a percent sign, because it refers to a round-trip time in milliseconds. "+
			"Write %s%s", part, operator, number)
	}
	return patternElement{operator: operator, threshold: threshold}, nil
}

// HistoryMinutesNeeded returns the largest number of minutes that a match can cover. The daemon keeps at
// least this many minutes of history for the targets with the alert.
func (pattern *Pattern) HistoryMinutesNeeded() int {
	minutes := 0
	for _, element := range pattern.elements {
		switch {
		case element.wildcardMaximum > 0:
			minutes += element.wildcardMaximum
		case !element.isStart:
			minutes++
		}
	}
	return minutes
}
