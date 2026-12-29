package outage

import (
	"cmp"
	"math"
	"slices"
	"sort"
)

// Period includes its start, but not its end.
type Period struct {
	StartUnixSeconds float64
	EndUnixSeconds   float64
}

func (period Period) Seconds() float64 {
	return period.EndUnixSeconds - period.StartUnixSeconds
}

// Within returns the intersection of two periods. Its length is zero or negative if they do not overlap.
func (period Period) Within(other Period) Period {
	return Period{
		StartUnixSeconds: max(period.StartUnixSeconds, other.StartUnixSeconds),
		EndUnixSeconds:   min(period.EndUnixSeconds, other.EndUnixSeconds),
	}
}

// Span returns the period itself. Types that embed Period, such as Row and Silence, thereby meet the
// constraint of Overlapping.
func (period Period) Span() Period {
	return period
}

// Overlapping returns the elements that overlap a period. The elements must be sorted and must not overlap
// each other. A binary search finds the first one, so the function is fast for long lists and short periods.
func Overlapping[Element interface{ Span() Period }](elements []Element, period Period) []Element {
	first := sort.Search(len(elements), func(index int) bool {
		return elements[index].Span().EndUnixSeconds > period.StartUnixSeconds
	})
	last := first
	for last < len(elements) && elements[last].Span().StartUnixSeconds < period.EndUnixSeconds {
		last++
	}
	return elements[first:last]
}

// Periods is a sorted list of periods that neither overlap nor touch each other.
type Periods []Period

// NewPeriods returns the union of the periods, which can be unsorted and overlap.
func NewPeriods(periods ...Period) Periods {
	sorted := slices.Clone(periods)
	slices.SortFunc(sorted, func(first Period, second Period) int {
		return cmp.Compare(first.StartUnixSeconds, second.StartUnixSeconds)
	})
	var joined Periods
	for _, period := range sorted {
		last := len(joined) - 1
		switch {
		case period.Seconds() <= 0:
			continue
		case last >= 0 && period.StartUnixSeconds <= joined[last].EndUnixSeconds:
			joined[last].EndUnixSeconds = max(joined[last].EndUnixSeconds, period.EndUnixSeconds)
		default:
			joined = append(joined, period)
		}
	}
	return joined
}

// Seconds returns the total length of all periods.
func (periods Periods) Seconds() float64 {
	seconds := 0.0
	for _, period := range periods {
		seconds += period.Seconds()
	}
	return seconds
}

func (periods Periods) Intersect(others Periods) Periods {
	var common Periods
	for len(periods) > 0 && len(others) > 0 {
		period := periods[0].Within(others[0])
		if period.Seconds() > 0 {
			common = append(common, period)
		}
		if periods[0].EndUnixSeconds < others[0].EndUnixSeconds {
			periods = periods[1:]
		} else {
			others = others[1:]
		}
	}
	return common
}

// At returns the period that contains the moment.
func (periods Periods) At(moment float64) (Period, bool) {
	index := periods.firstAfter(moment)
	if index == len(periods) || periods[index].StartUnixSeconds > moment {
		return Period{}, false
	}
	return periods[index], true
}

func (periods Periods) Contains(moment float64) bool {
	_, isContained := periods.At(moment)
	return isContained
}

// endBefore returns the end of the last period that ended at or before the moment, or negative infinity if
// there is none.
func (periods Periods) endBefore(moment float64) float64 {
	index := periods.firstAfter(moment)
	if index == 0 {
		return math.Inf(-1)
	}
	return periods[index-1].EndUnixSeconds
}

// StartAfter returns the start of the first period that ends after the moment, or infinity if there is none.
// The moment must not lie within a period.
func (periods Periods) StartAfter(moment float64) float64 {
	index := periods.firstAfter(moment)
	if index == len(periods) {
		return math.Inf(1)
	}
	return periods[index].StartUnixSeconds
}

// firstAfter returns the index of the first period that ends after the moment, or the length of the list if
// there is none.
func (periods Periods) firstAfter(moment float64) int {
	return sort.Search(len(periods), func(index int) bool {
		return periods[index].EndUnixSeconds > moment
	})
}

// Subtract returns the time that is in periods, but not in others.
func (periods Periods) Subtract(others Periods) Periods {
	var gaps Periods
	gap := Period{StartUnixSeconds: math.Inf(-1), EndUnixSeconds: math.Inf(1)}
	for _, other := range others {
		gaps = append(gaps, Period{StartUnixSeconds: gap.StartUnixSeconds, EndUnixSeconds: other.StartUnixSeconds})
		gap.StartUnixSeconds = other.EndUnixSeconds
	}
	return periods.Intersect(append(gaps, gap))
}

// Within returns the parts of the list that lie within a period.
func (periods Periods) Within(period Period) Periods {
	return Periods(Overlapping(periods, period)).Intersect(Periods{period})
}
