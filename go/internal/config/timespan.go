package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// maximumTimeSpanSeconds is 100 years.
const maximumTimeSpanSeconds = 100 * 365 * 86400

// ParseTimeSpan converts SmokePing time spans ("90", "45m", "3h", "10d", "2w", "1y") to seconds. Command-line
// options such as --last use the same syntax.
func ParseTimeSpan(text string) (int64, error) {
	span := strings.TrimSpace(text)
	if span == "" {
		return 0, errors.New("the time span is empty. Write a number with a unit, such as 3h for 3 hours or 10d for 10 days")
	}
	numberText := span
	unitSeconds := int64(1) // spans without a unit are in seconds
	lastCharacterSeconds, endsInUnit := timeSpanUnitSeconds(span[len(span)-1])
	if endsInUnit {
		numberText = span[:len(span)-1]
		unitSeconds = lastCharacterSeconds
	}
	number, err := strconv.ParseInt(numberText, 10, 64)
	if err != nil || number < 1 || number > maximumTimeSpanSeconds/unitSeconds {
		return 0, fmt.Errorf("the time span %q is not valid. Write a number of seconds, or a number with the unit m, h, d, w or y, "+
			"such as 3h for 3 hours or 10d for 10 days", text)
	}
	return number * unitSeconds, nil
}

func timeSpanUnitSeconds(unit byte) (int64, bool) {
	switch unit {
	case 's':
		return 1, true
	case 'm':
		return 60, true
	case 'h':
		return 3600, true
	case 'd':
		return 86400, true
	case 'w':
		return 7 * 86400, true
	case 'y':
		return 365 * 86400, true
	}
	return 0, false
}
