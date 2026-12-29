package jsonvalue

import (
	"encoding/json"
	"math"
	"testing"
)

func TestNullWhenNotFinite(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if nullable := NullWhenNotFinite(value); nullable != nil {
			t.Errorf("NullWhenNotFinite(%v) = %v, want nil", value, *nullable)
		}
	}
	nullable := NullWhenNotFinite(1.5)
	if nullable == nil || *nullable != 1.5 {
		t.Fatalf("NullWhenNotFinite(1.5) = %v, want 1.5", nullable)
	}
}

func TestNullsWhenNotFinite(t *testing.T) {
	nullables := NullsWhenNotFinite([]float64{0.001, math.NaN()})
	encoded, err := json.Marshal(nullables)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != "[0.001,null]" {
		t.Fatalf("NullsWhenNotFinite([0.001, NaN]) encodes as %s, want [0.001,null]", encoded)
	}
}

func TestNullsWhenNotFiniteWritesNoValuesAsAnEmptyList(t *testing.T) {
	encoded, err := json.Marshal(NullsWhenNotFinite(nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != "[]" {
		t.Fatalf("NullsWhenNotFinite(nil) encodes as %s, want []", encoded)
	}
}

func TestNullWhenZero(t *testing.T) {
	if text, number := NullWhenZero(""), NullWhenZero(0); text != nil || number != nil {
		t.Errorf("got %v and %v for an empty text and 0, want nil", text, number)
	}
	for _, text := range []string{"", "en0"} {
		if got := ZeroWhenNull(NullWhenZero(text)); got != text {
			t.Errorf("%q becomes %q in both conversions", text, got)
		}
	}
}

func TestNaNWhenNull(t *testing.T) {
	known := 2.5
	if number := NaNWhenNull(&known); number != known {
		t.Errorf("NaNWhenNull(2.5) = %v, want 2.5", number)
	}
	if number := NaNWhenNull(nil); !math.IsNaN(number) {
		t.Errorf("NaNWhenNull(nil) = %v, want NaN", number)
	}
}
