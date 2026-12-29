package minute

import (
	"testing"
	"time"
)

func TestTheLengthOfAMinute(t *testing.T) {
	if got := readLength(""); got != time.Minute {
		t.Errorf("a minute has %v without the variable, want a real minute", got)
	}
	if got := readLength("2"); got != 2*time.Second {
		t.Errorf("a minute has %v with the value 2, want 2 seconds", got)
	}
}

func TestAnInvalidLengthStopsTheTest(t *testing.T) {
	for _, value := range []string{"0", "61", "2s", "-1"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("the value %q is accepted", value)
				}
			}()
			readLength(value)
		}()
	}
}
