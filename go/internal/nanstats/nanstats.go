// Package nanstats calculates statistics of number series in which NaN marks a missing value, such as the
// median of a minute without a response.
package nanstats

import (
	"math"
	"slices"
)

// Summary contains statistics of the values that are not NaN.
type Summary struct {
	// CountOfNumbers is the number of values that are not NaN.
	CountOfNumbers int
	sum            float64
	// Minimum is positive infinity if CountOfNumbers is 0.
	Minimum float64
	// Maximum is negative infinity if CountOfNumbers is 0.
	Maximum float64
}

// Mean returns NaN if CountOfNumbers is 0.
func (summary Summary) Mean() float64 {
	if summary.CountOfNumbers == 0 {
		return math.NaN()
	}
	return summary.sum / float64(summary.CountOfNumbers)
}

// Summarize ignores NaN but counts infinities as numbers.
func Summarize(values []float64) Summary {
	summary := Summary{Minimum: math.Inf(1), Maximum: math.Inf(-1)}
	for _, value := range values {
		if math.IsNaN(value) {
			continue
		}
		summary.CountOfNumbers++
		summary.sum += value
		summary.Minimum = min(summary.Minimum, value)
		summary.Maximum = max(summary.Maximum, value)
	}
	return summary
}

// Median returns the median of the values that are not NaN, or NaN if there are none. It does not modify
// values.
func Median(values []float64) float64 {
	numbers := slices.DeleteFunc(slices.Clone(values), math.IsNaN)
	if len(numbers) == 0 {
		return math.NaN()
	}
	slices.Sort(numbers)
	middle := len(numbers) / 2
	if len(numbers)%2 == 1 {
		return numbers[middle]
	}
	return (numbers[middle-1] + numbers[middle]) / 2
}
