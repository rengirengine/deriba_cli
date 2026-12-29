// Package minute contains the length of a minute. The recorder summarizes the pings of each minute. Tests of
// the complete program shorten the minutes, so that they do not have to wait.
package minute

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// LengthVariable is an environment variable for tests. It contains the length of a minute in seconds.
const LengthVariable = "DERIBA_TEST_MINUTE_SECONDS"

var length = readLength(os.Getenv(LengthVariable))

// LongestDelay is the longest time between the end of a minute and the time at which its results can be read.
// If the last pings of a minute are lost, the minute is completed up to one minute later.
const LongestDelay = 3 * time.Minute

func Length() time.Duration {
	return length
}

func HourLength() time.Duration {
	return 60 * length
}

// readLength panics if the value is not valid. Otherwise, the test would silently wait for real minutes.
func readLength(value string) time.Duration {
	if value == "" {
		return time.Minute
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 1 || seconds > 60 {
		panic(fmt.Sprintf("%s=%s is not a number of seconds from 1 to 60", LengthVariable, value))
	}
	return time.Duration(seconds) * time.Second
}
