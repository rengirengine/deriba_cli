// Package jsonvalue converts values between Go and JSON. In all JSON documents of Deriba, an unknown value is
// null and never 0 or an empty text.
//
// In Go, an unknown measurement is NaN, which JSON does not support. An unknown value of another kind is the
// zero value of its type.
package jsonvalue

import "math"

// NullWhenNotFinite returns nil for NaN and infinity. Otherwise, it returns a pointer to the value.
func NullWhenNotFinite(value float64) *float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

// Rounded returns the value with three digits after the decimal point. A time in milliseconds then has a
// precision of one microsecond.
func Rounded(value float64) float64 {
	return math.Round(value*1000) / 1000
}

// RoundedOrNull returns nil if the value is not finite.
func RoundedOrNull(value float64) *float64 {
	return NullWhenNotFinite(Rounded(value))
}

// NullWhenZero returns nil for the zero value of a type, such as an empty text. Otherwise, it returns a
// pointer to the value.
func NullWhenZero[Value comparable](value Value) *Value {
	var zero Value
	if value == zero {
		return nil
	}
	return &value
}

// ZeroWhenNull returns the zero value of the type for nil.
func ZeroWhenNull[Value any](value *Value) Value {
	if value == nil {
		var zero Value
		return zero
	}
	return *value
}

// NullsWhenNotFinite converts each value with NullWhenNotFinite. For a nil slice, it returns an empty slice,
// which encoding/json encodes as [] instead of null.
func NullsWhenNotFinite(values []float64) []*float64 {
	nullableValues := make([]*float64, len(values))
	for index, value := range values {
		nullableValues[index] = NullWhenNotFinite(value)
	}
	return nullableValues
}

// NaNWhenNull returns NaN for nil.
func NaNWhenNull(value *float64) float64 {
	if value == nil {
		return math.NaN()
	}
	return *value
}
