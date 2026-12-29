package chart

import (
	"math"
	"time"
)

type timeTick struct {
	moment time.Time
	// column is the index of the plot column that contains the tick.
	column int
	// label is a time such as "18:00", "Thu 3" or "Jan". The first tick of a new day, month or year is labeled
	// with that day, month or year instead, such as "Sat 5" at midnight.
	label string
	// startsLongerUnit is true for the first tick of a new day, month or year. The charts emphasize its label.
	startsLongerUnit bool
}

type tickUnitKind int

const (
	tickUnitMinutes tickUnitKind = iota
	tickUnitDays
	tickUnitWeeks
	tickUnitMonths
	tickUnitYears
)

// tickUnit is the distance between two ticks, such as 3 hours or 1 month. Ticks fall on multiples of it in
// local time, such as 00:00, 03:00 and 06:00, Mondays, or the first day of a month.
type tickUnit struct {
	kind  tickUnitKind
	count int
	// The three layouts are formats of the package time.
	labelLayout string
	// longerUnitLayout formats the day, month or year of a tick, in order to detect the start of a new one. It
	// is empty for units that do not mark a new day, month or year.
	longerUnitLayout string
	// longerUnitLabelLayout is the format of the label at the start of a new day, month or year, such as "Mon 2"
	// at midnight.
	longerUnitLabelLayout string
}

// tickUnits returns the available distances in ascending order.
func tickUnits() []tickUnit {
	hourLabels := tickUnit{kind: tickUnitMinutes, labelLayout: "15:04", longerUnitLayout: "2006-01-02", longerUnitLabelLayout: "Mon 2"}
	units := []tickUnit{}
	for _, minutes := range []int{1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720} {
		unit := hourLabels
		unit.count = minutes
		units = append(units, unit)
	}
	units = append(units,
		tickUnit{kind: tickUnitDays, count: 1, labelLayout: "Mon 2", longerUnitLayout: "2006-01", longerUnitLabelLayout: "Jan 2"},
		tickUnit{kind: tickUnitDays, count: 2, labelLayout: "Mon 2", longerUnitLayout: "2006-01", longerUnitLabelLayout: "Jan 2"},
		tickUnit{kind: tickUnitWeeks, count: 1, labelLayout: "Jan 2"},
		tickUnit{kind: tickUnitMonths, count: 1, labelLayout: "Jan", longerUnitLayout: "2006", longerUnitLabelLayout: "2006"},
		tickUnit{kind: tickUnitMonths, count: 3, labelLayout: "Jan", longerUnitLayout: "2006", longerUnitLabelLayout: "2006"},
		tickUnit{kind: tickUnitYears, count: 1, labelLayout: "2006"},
		tickUnit{kind: tickUnitYears, count: 5, labelLayout: "2006"},
	)
	return units
}

// approximateSeconds returns the average length, because months and years vary.
func (unit tickUnit) approximateSeconds() float64 {
	switch unit.kind {
	case tickUnitMinutes:
		return float64(unit.count) * 60
	case tickUnitDays:
		return float64(unit.count) * 86400
	case tickUnitWeeks:
		return float64(unit.count) * 7 * 86400
	case tickUnitMonths:
		return float64(unit.count) * 30.44 * 86400
	}
	return float64(unit.count) * 365.25 * 86400
}

// floor returns the latest tick at or before moment, in the time zone of moment.
func (unit tickUnit) floor(moment time.Time) time.Time {
	year, month, day := moment.Date()
	location := moment.Location()
	switch unit.kind {
	case tickUnitMinutes:
		minuteOfDay := moment.Hour()*60 + moment.Minute()
		return time.Date(year, month, day, 0, minuteOfDay/unit.count*unit.count, 0, 0, location)
	case tickUnitDays:
		// With a distance of two days, ticks fall on odd days. The last day of a month is skipped, because the
		// first day of the next month follows directly and the two labels would overlap.
		tickDay := (day-1)/unit.count*unit.count + 1
		daysInMonth := time.Date(year, month+1, 0, 0, 0, 0, 0, location).Day()
		if unit.count > 1 && tickDay == daysInMonth {
			tickDay -= unit.count
		}
		return time.Date(year, month, tickDay, 0, 0, 0, 0, location)
	case tickUnitWeeks:
		daysSinceMonday := (int(moment.Weekday()) + 6) % 7
		return time.Date(year, month, day-daysSinceMonday, 0, 0, 0, 0, location)
	case tickUnitMonths:
		monthIndex := (int(month) - 1) / unit.count * unit.count
		return time.Date(year, time.Month(monthIndex+1), 1, 0, 0, 0, 0, location)
	}
	return time.Date(year/unit.count*unit.count, time.January, 1, 0, 0, 0, 0, location)
}

// next returns the tick after moment. time.Date calculates in local time, so the ticks stay on full hours or
// days when daylight saving time begins or ends.
func (unit tickUnit) next(moment time.Time) time.Time {
	year, month, day := moment.Date()
	location := moment.Location()
	var later time.Time
	switch unit.kind {
	case tickUnitMinutes:
		later = time.Date(year, month, day, moment.Hour(), moment.Minute()+unit.count, 0, 0, location)
	case tickUnitDays:
		later = time.Date(year, month, day+unit.count, 0, 0, 0, 0, location)
		if !unit.floor(later).After(moment) {
			// The last day of the month is not a tick (see floor).
			later = time.Date(year, month+1, 1, 0, 0, 0, 0, location)
		}
	case tickUnitWeeks:
		later = time.Date(year, month, day+7*unit.count, 0, 0, 0, 0, location)
	case tickUnitMonths:
		later = time.Date(year, month+time.Month(unit.count), 1, 0, 0, 0, 0, location)
	default:
		later = time.Date(year+unit.count, time.January, 1, 0, 0, 0, 0, location)
	}
	aligned := unit.floor(later)
	// When daylight saving time ends, one hour occurs twice in local time, and time.Date can return the earlier
	// occurrence. Adding the distance in absolute time prevents an endless loop.
	if !aligned.After(moment) {
		return moment.Add(time.Duration(unit.approximateSeconds() * float64(time.Second)))
	}
	return aligned
}

// chooseTickUnit returns the shortest unit whose labels have a gap of at least 4 columns between them, or the
// longest unit if none fits.
func chooseTickUnit(windowSeconds float64, width int) tickUnit {
	units := tickUnits()
	for _, unit := range units {
		columnsBetweenTicks := unit.approximateSeconds() / windowSeconds * float64(width)
		if columnsBetweenTicks >= float64(len(unit.labelLayout)+4) {
			return unit
		}
	}
	return units[len(units)-1]
}

// timeTicks returns the ticks from start to end on a plot of width columns, in the time zone of start. The
// first and the last column do not contain ticks, because labels cannot be centered there. The day of start
// is not marked, because the subtitle of the chart contains it.
func timeTicks(start time.Time, end time.Time, width int) []timeTick {
	windowSeconds := end.Sub(start).Seconds()
	if windowSeconds <= 0 || width <= 0 {
		return nil
	}
	unit := chooseTickUnit(windowSeconds, width)
	var ticks []timeTick
	previousLongerUnit := ""
	if unit.longerUnitLayout != "" {
		previousLongerUnit = start.Format(unit.longerUnitLayout)
	}
	for moment := unit.floor(start); moment.Before(end); moment = unit.next(moment) {
		if moment.Before(start) {
			continue
		}
		fractionOfWindow := moment.Sub(start).Seconds() / windowSeconds
		column := int(math.Floor(fractionOfWindow * float64(width)))
		if column < 1 || column > width-2 {
			continue
		}
		tick := timeTick{moment: moment, column: column, label: moment.Format(unit.labelLayout)}
		if unit.longerUnitLayout != "" {
			longerUnit := moment.Format(unit.longerUnitLayout)
			if longerUnit != previousLongerUnit {
				tick.label = moment.Format(unit.longerUnitLabelLayout)
				tick.startsLongerUnit = true
			}
			previousLongerUnit = longerUnit
		}
		ticks = append(ticks, tick)
	}
	return ticks
}
