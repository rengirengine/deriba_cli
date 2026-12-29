package chart

import (
	"slices"
	"testing"
	"time"
)

// tickLabels returns all labels, and the labels of the ticks that start a new day, month or year.
func tickLabels(ticks []timeTick) ([]string, []string) {
	var labels, longerUnitLabels []string
	for _, tick := range ticks {
		labels = append(labels, tick.label)
		if tick.startsLongerUnit {
			longerUnitLabels = append(longerUnitLabels, tick.label)
		}
	}
	return labels, longerUnitLabels
}

func TestTimeTicksFallOnEvenTimes(t *testing.T) {
	zone := time.FixedZone("+03", 3*3600)
	start := time.Date(2026, time.December, 8, 15, 5, 0, 0, zone)
	ticks := timeTicks(start, start.Add(24*time.Hour), 100)
	labels, longerUnitLabels := tickLabels(ticks)
	// The tick at midnight shows the new day. The tick at 15:00 is omitted, because it falls into the last
	// column.
	wantLabels := []string{"18:00", "21:00", "Wed 9", "03:00", "06:00", "09:00", "12:00"}
	if !slices.Equal(labels, wantLabels) || !slices.Equal(longerUnitLabels, []string{"Wed 9"}) {
		t.Fatalf("labels %q with the new days %q, want %q with Wed 9", labels, longerUnitLabels, wantLabels)
	}
	// 18:00 is 2 hours and 55 minutes after the start, which corresponds to column 12.15 of 100.
	if ticks[0].column != 12 {
		t.Fatalf("18:00 is in column %d, want 12", ticks[0].column)
	}
	if !ticks[2].moment.Equal(time.Date(2026, time.December, 9, 0, 0, 0, 0, zone)) {
		t.Fatalf("the tick of Wed 9 is at %s, want midnight", ticks[2].moment)
	}
}

func TestTimeTicksOfLongWindows(t *testing.T) {
	zone := time.FixedZone("+03", 3*3600)
	for _, c := range []struct {
		end                  time.Time
		days                 int
		width                int
		wantLabels           []string
		wantLongerUnitLabels []string
	}{
		{
			end:        time.Date(2026, time.December, 9, 15, 0, 0, 0, zone),
			days:       7,
			width:      98,
			wantLabels: []string{"Thu 3", "Fri 4", "Sat 5", "Sun 6", "Mon 7", "Tue 8", "Wed 9"},
		},
		{
			// The first day of a month shows the name of the month.
			end:                  time.Date(2026, time.December, 3, 15, 0, 0, 0, zone),
			days:                 7,
			width:                98,
			wantLabels:           []string{"Fri 27", "Sat 28", "Sun 29", "Mon 30", "Dec 1", "Wed 2", "Thu 3"},
			wantLongerUnitLabels: []string{"Dec 1"},
		},
		{
			// Ticks every two days skip the last day of a month with an odd number of days. Otherwise, its label and
			// the label of the next month would overlap.
			end:                  time.Date(2027, time.January, 7, 15, 0, 0, 0, zone),
			days:                 14,
			width:                72,
			wantLabels:           []string{"Fri 25", "Sun 27", "Tue 29", "Jan 1", "Sun 3", "Tue 5", "Thu 7"},
			wantLongerUnitLabels: []string{"Jan 1"},
		},
		{
			// February of a leap year also has an odd number of days.
			end:                  time.Date(2028, time.March, 6, 15, 0, 0, 0, zone),
			days:                 14,
			width:                72,
			wantLabels:           []string{"Wed 23", "Fri 25", "Sun 27", "Mar 1", "Fri 3", "Sun 5"},
			wantLongerUnitLabels: []string{"Mar 1"},
		},
		{
			// Months with an even number of days keep all odd days.
			end:                  time.Date(2026, time.December, 5, 15, 0, 0, 0, zone),
			days:                 14,
			width:                72,
			wantLabels:           []string{"Mon 23", "Wed 25", "Fri 27", "Sun 29", "Dec 1", "Thu 3", "Sat 5"},
			wantLongerUnitLabels: []string{"Dec 1"},
		},
		{
			// Weeks start on Monday.
			end:        time.Date(2026, time.December, 9, 15, 0, 0, 0, zone),
			days:       30,
			width:      68,
			wantLabels: []string{"Nov 16", "Nov 23", "Nov 30", "Dec 7"},
		},
		{
			// January shows the year.
			end:                  time.Date(2026, time.December, 9, 15, 0, 0, 0, zone),
			days:                 365,
			width:                100,
			wantLabels:           []string{"2026", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
			wantLongerUnitLabels: []string{"2026"},
		},
	} {
		labels, longerUnitLabels := tickLabels(timeTicks(c.end.AddDate(0, 0, -c.days), c.end, c.width))
		if !slices.Equal(labels, c.wantLabels) || !slices.Equal(longerUnitLabels, c.wantLongerUnitLabels) {
			t.Errorf("%d days to %s in %d columns: labels %q with the longer units %q, want %q with %q",
				c.days, c.end.Format(time.DateOnly), c.width, labels, longerUnitLabels, c.wantLabels, c.wantLongerUnitLabels)
		}
	}
}

// TestTimeTicksAcrossDaylightSavingTime checks both clock changes in Berlin. Ticks must advance without
// duplicate columns or repeated labels.
func TestTimeTicksAcrossDaylightSavingTime(t *testing.T) {
	location, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("the time zone database is not available:", err)
	}
	for _, start := range []time.Time{
		time.Date(2026, time.March, 28, 12, 0, 0, 0, location),
		time.Date(2026, time.October, 24, 12, 0, 0, 0, location),
	} {
		for _, width := range []int{40, 80, 200, 1000} {
			ticks := timeTicks(start, start.Add(24*time.Hour), width)
			if len(ticks) < 2 {
				t.Fatalf("%s in %d columns: %d ticks", start, width, len(ticks))
			}
			for index := 1; index < len(ticks); index++ {
				previous, tick := ticks[index-1], ticks[index]
				if tick.column <= previous.column || tick.label == previous.label {
					t.Fatalf("%s in %d columns: tick %q in column %d follows %q in column %d",
						start, width, tick.label, tick.column, previous.label, previous.column)
				}
			}
		}
	}
}
