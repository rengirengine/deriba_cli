package textfmt

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTableAlignsWordsLeftAndNumbersRight(t *testing.T) {
	var b strings.Builder
	columns := []Column{{Title: "target"}, {Title: "median ms", AlignRight: true}, {Title: "probe"}}
	rows := [][]string{{"Internet.Cloudflare", "12.0", "ICMP"}, {"Web.Apple", "123.4", "HTTP"}}
	Table(&b, columns, rows)
	want := "target               median ms  probe\n" +
		"Internet.Cloudflare       12.0  ICMP\n" +
		"Web.Apple                123.4  HTTP\n"
	if b.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestTableCountsRunesAndNeverLeavesTrailingSpaces(t *testing.T) {
	var b strings.Builder
	columns := []Column{{Title: "unit"}, {Title: "note"}}
	// "µs" has two runes but three bytes. The last cell of the short row is missing.
	Table(&b, columns, [][]string{{"µs", "micro"}, {"milliseconds"}})
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if lines[1] != "µs            micro" {
		t.Errorf("rune-counted padding: %q", lines[1])
	}
	for _, line := range lines {
		if strings.HasSuffix(line, " ") {
			t.Errorf("trailing space in %q", line)
		}
	}
}

func TestWrap(t *testing.T) {
	for _, c := range []struct {
		text  string
		width int
		want  []string
	}{
		{"aaa bbb ccc", 7, []string{"aaa bbb", "ccc"}},
		{"  spaced   out  ", 20, []string{"spaced out"}},
		{"a verylongword b", 5, []string{"a", "verylongword", "b"}}, // the long word is not cut
		{"", 10, nil},
		{"ünïcödé wörds", 7, []string{"ünïcödé", "wörds"}},
	} {
		if got := Wrap(c.text, c.width); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Wrap(%q, %d) = %q, want %q", c.text, c.width, got, c.want)
		}
	}
}

func TestMilliseconds(t *testing.T) {
	for value, want := range map[float64]string{
		0.0523: "0.052", 0.9996: "1.00", 1.234: "1.23", 9.996: "10.0", 12.34: "12.3", 123.45: "123.5", 0: "0.000",
	} {
		if got := Milliseconds(value); got != want {
			t.Errorf("Milliseconds(%v) = %q, want %q", value, got, want)
		}
	}
}

func TestPercent(t *testing.T) {
	for _, c := range []struct {
		percent float64
		want    string
		inWords string
	}{
		{percent: 0, want: "0.0", inWords: "0.0%"},
		{percent: 0.001, want: "<0.1", inWords: "less than 0.1%"},
		{percent: 0.049, want: "<0.1", inWords: "less than 0.1%"},
		{percent: 0.05, want: "0.1", inWords: "0.1%"},
		{percent: 12.34, want: "12.3", inWords: "12.3%"},
		{percent: 99.94, want: "99.9", inWords: "99.9%"},
		{percent: 99.95, want: ">99.9", inWords: "more than 99.9%"},
		{percent: 99.999, want: ">99.9", inWords: "more than 99.9%"},
		{percent: 100, want: "100.0", inWords: "100.0%"},
	} {
		if got := Percent(c.percent); got != c.want {
			t.Errorf("Percent(%v) = %q, want %q", c.percent, got, c.want)
		}
		if got := PercentInWords(c.percent); got != c.inWords {
			t.Errorf("PercentInWords(%v) = %q, want %q", c.percent, got, c.inWords)
		}
	}
}

func TestDuration(t *testing.T) {
	for seconds, want := range map[int64]string{
		1: "1 second", 45: "45 seconds", 90: "1.5 minutes", 3600: "1 hour", 7200: "2 hours",
		86400: "24 hours", 172800: "2 days", 302400: "3.5 days", 604800: "7 days", 15552000: "180 days",
	} {
		if got := Duration(seconds); got != want {
			t.Errorf("Duration(%d) = %q, want %q", seconds, got, want)
		}
	}
}

func TestDurationInTwoUnits(t *testing.T) {
	for seconds, want := range map[int64]string{
		0: "0 s", 59: "59 s", 60: "1 min", 200: "3 min 20 s", 3599: "59 min 59 s",
		3600: "1 h", 3659: "1 h", 4320: "1 h 12 min", 90_061: "25 h 1 min",
	} {
		if got := DurationInTwoUnits(seconds); got != want {
			t.Errorf("DurationInTwoUnits(%d) = %q, want %q", seconds, got, want)
		}
	}
}

func TestClockTime(t *testing.T) {
	zone := time.FixedZone("UTC+3", 3*3600)
	now := time.Date(2026, 12, 20, 18, 30, 0, 0, zone)
	for want, moment := range map[string]time.Time{
		"18:05:57": time.Date(2026, 12, 20, 18, 5, 57, 0, zone),
		// The day begins at midnight in the time zone of now.
		"00:00:00":         time.Date(2026, 12, 19, 21, 0, 0, 0, time.UTC),
		"2026-12-19 23:59": time.Date(2026, 12, 19, 20, 59, 59, 0, time.UTC),
		"2025-12-20 18:05": time.Date(2025, 12, 20, 18, 5, 57, 0, zone),
	} {
		if got := ClockTime(moment, now); got != want {
			t.Errorf("ClockTime(%v) = %q, want %q", moment, got, want)
		}
	}
}

func TestClockTimesHaveTheSameFormat(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 30, 0, 0, time.FixedZone("UTC+3", 3*3600))
	for want, start := range map[string]time.Time{
		"18:20:00 to 18:30:00":                 now.Add(-10 * time.Minute),
		"2026-12-19 18:30 to 2026-12-20 18:30": now.Add(-24 * time.Hour),
	} {
		if got := ClockTimes(start, now.UTC(), now); got != want {
			t.Errorf("ClockTimes(%v) = %q, want %q", start, got, want)
		}
	}
}

// In Berlin, clocks went back from 03:00 to 02:00 on October 25, 2026. The two hours between 02:00 and 03:00
// differ only in their time zone.
func TestTimeSpan(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, time.October, 25, 2, 30, 0, 0, time.UTC).In(berlin)
	for length, want := range map[time.Duration]string{
		time.Hour:     "02:30 to 03:30 CET",
		2 * time.Hour: "02:30 CEST to 03:30 CET",
	} {
		if got := TimeSpan(end.Add(-length), "15:04", end, "15:04"); got != want {
			t.Errorf("TimeSpan() of %s = %q, want %q", length, got, want)
		}
	}
}

func TestBitRate(t *testing.T) {
	for bitsPerSecond, want := range map[float64]string{
		0: "0 bit/s", 850: "850 bit/s", 999.4: "999 bit/s", 999.6: "1.00 kbit/s", 12_400: "12.4 kbit/s",
		310_000: "310 kbit/s", 999_600: "1.00 Mbit/s", 1_250_000: "1.25 Mbit/s", 866_000_000: "866 Mbit/s",
		2_400_000_000: "2.40 Gbit/s", 25_000_000_000_000: "25000 Gbit/s", -1_250_000: "-1.25 Mbit/s",
	} {
		if got := BitRate(bitsPerSecond); got != want {
			t.Errorf("BitRate(%v) = %q, want %q", bitsPerSecond, got, want)
		}
	}
	for _, notFinite := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := BitRate(notFinite); got != "-" {
			t.Errorf("BitRate(%v) = %q, want a dash", notFinite, got)
		}
	}
}

func TestValueWithUnit(t *testing.T) {
	for _, c := range [][3]string{
		{"1.5", "seconds", "1.5 seconds"}, {"1", "seconds", "1 second"}, {"56", "bytes", "56 bytes"},
		{"automatic", "", "automatic"}, {"", "seconds", ""},
	} {
		if got := ValueWithUnit(c[0], c[1]); got != c[2] {
			t.Errorf("ValueWithUnit(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestCount(t *testing.T) {
	for _, testCase := range []struct {
		count int
		noun  string
		want  string
	}{
		{0, "probe", "0 probes"},
		{1, "probe", "1 probe"},
		{2, "measured target", "2 measured targets"},
		{1, "entry", "1 entry"},
		{3, "entry", "3 entries"},
		{3, "gateway", "3 gateways"},
	} {
		if got := Count(testCase.count, testCase.noun); got != testCase.want {
			t.Errorf("Count(%d, %q) = %q, want %q", testCase.count, testCase.noun, got, testCase.want)
		}
	}
}

func TestTimes(t *testing.T) {
	for count, want := range []string{"0 times", "once", "2 times"} {
		if got := Times(count); got != want {
			t.Errorf("Times(%d) = %q, want %q", count, got, want)
		}
	}
}

func TestJoinWithConjunction(t *testing.T) {
	for _, testCase := range []struct {
		items []string
		want  string
	}{
		{nil, ""},
		{[]string{"A"}, "A"},
		{[]string{"A", "B"}, "A or B"},
		{[]string{"A", "B", "C"}, "A, B or C"},
	} {
		if got := JoinWithConjunction(testCase.items, "or"); got != testCase.want {
			t.Errorf("JoinWithConjunction(%q) = %q, want %q", testCase.items, got, testCase.want)
		}
	}
}

func TestPrintable(t *testing.T) {
	for text, want := range map[string]string{
		"Café 2.4 GHz 🏠":           "Café 2.4 GHz 🏠",
		"\x1b[2K\rFAKE LINE\n":     " [2K FAKE LINE ",
		"title\u009b0m":            "title 0m",
		"evil\u202eexe.txt\u2066a": "evil exe.txt a",
		"broken \x9b[2K":           "broken \uFFFD[2K",
		"":                         "",
	} {
		if got := Printable(text); got != want {
			t.Errorf("Printable(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestShorten(t *testing.T) {
	for text, want := range map[string]string{"": "", "Straße": "Straße", "Straßen": "Straß…"} {
		if got := Shorten(text, 6); got != want {
			t.Errorf("Shorten(%q, 6) = %q, want %q", text, got, want)
		}
	}
}
