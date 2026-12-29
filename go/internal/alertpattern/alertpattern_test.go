package alertpattern

import (
	"math"
	"math/rand"
	"strings"
	"testing"
)

var U = math.NaN()

func mustParse(t *testing.T, kind Kind, text string) *Pattern {
	t.Helper()
	p, err := Parse(kind, text)
	if err != nil {
		t.Fatalf("Parse(%s, %q): %v", kind, text, err)
	}
	return p
}

func TestParseAcceptsSmokePingSyntax(t *testing.T) {
	for _, c := range []struct {
		kind Kind
		text string
	}{
		{KindPacketLossPercent, ">0%,*12*,>0%,*12*,>0%"},
		{KindPacketLossPercent, "==0%,==0%,==0%,==U,>0%,>0%,>0%"},
		{KindPacketLossPercent, "==S , >0% ,>0%"},
		{KindMedianRoundTripTimeMilliseconds, "<10,<10,<10,<10,<10,<100,>100,>100,>100"},
		{KindMedianRoundTripTimeMilliseconds, ">=12.5, <=3, !=U, ==U"},
		{KindPacketLossPercent, ">50%"},
	} {
		mustParse(t, c.kind, c.text)
	}
}

func TestParseRejectsWithPreciseMessages(t *testing.T) {
	for _, c := range []struct {
		kind       Kind
		text, want string
	}{
		{KindPacketLossPercent, ">0%,banana", `the pattern element "banana" is not valid. Write a condition such as >10%, a wildcard such as *12*`},
		{KindPacketLossPercent, ">10", `the pattern element ">10" requires a percent sign, because it refers to the packet loss. Write >10%`},
		{KindMedianRoundTripTimeMilliseconds, ">10%", `the pattern element ">10%" must not have a percent sign, because it refers to a round-trip time in milliseconds. Write >10`},
		{KindPacketLossPercent, "", "the pattern is empty. Write a condition such as >10%"},
		{KindPacketLossPercent, ">0%,,>0%", `element 2 of the pattern ">0%,,>0%" is empty`},
		{KindPacketLossPercent, ">0%,==S", "==S, which stands for the beginning of the measurements, must be the first element of the pattern"},
		{KindPacketLossPercent, "!=S", `the pattern element "!=S" is not valid. Write ==S for the beginning of the measurements`},
		{KindPacketLossPercent, "*0*", `the wildcard "*0*" is not valid. Write a number of minutes from 1 to 10000 between the asterisks`},
		{KindPacketLossPercent, "*12*", `the pattern "*12*" requires at least one condition such as >10%`},
		{KindPacketLossPercent, "<U", `the pattern element "<U" is not valid. Write ==U or !=U, because U stands for an unknown value`},
		{"jitter", ">1", `the alert type "jitter" is not valid. Write loss or rtt`},
	} {
		_, err := Parse(c.kind, c.text)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Parse(%s, %q) error = %v, want %q", c.kind, c.text, err, c.want)
		}
	}
}

func TestMatchingSemantics(t *testing.T) {
	cases := []struct {
		kind     Kind
		pattern  string
		values   []float64
		complete bool
		want     bool
	}{
		// The last element is compared with the latest value.
		{KindPacketLossPercent, ">0%", []float64{0, 0, 5}, false, true},
		{KindPacketLossPercent, ">0%", []float64{5, 5, 0}, false, false},
		{KindPacketLossPercent, ">0%,>0%,>0%", []float64{5, 5}, true, false}, // not enough history
		{KindPacketLossPercent, "==0%,==0%,==0%,==0%,>0%,>0%,>0%", []float64{0, 0, 0, 0, 5, 10, 15}, false, true},
		{KindPacketLossPercent, "==0%,==0%,==0%,==0%,>0%,>0%,>0%", []float64{0, 0, 0, 5, 5, 10, 15}, false, false},
		// Wildcards match from 0 to N values.
		{KindPacketLossPercent, ">0%,*2*,>0%", []float64{5, 5}, false, true},
		{KindPacketLossPercent, ">0%,*2*,>0%", []float64{5, 0, 0, 5}, false, true},
		{KindPacketLossPercent, ">0%,*2*,>0%", []float64{5, 0, 0, 0, 5}, false, false},
		{KindPacketLossPercent, ">0%,*12*,>0%,*12*,>0%", []float64{5, 0, 0, 0, 5, 0, 0, 0, 0, 0, 5}, false, true},
		// Comparisons with a number do not match an unknown value.
		{KindMedianRoundTripTimeMilliseconds, ">100", []float64{U}, false, false},
		{KindMedianRoundTripTimeMilliseconds, "==U", []float64{50, U}, false, true},
		{KindMedianRoundTripTimeMilliseconds, "!=U", []float64{U, 50}, false, true},
		{KindMedianRoundTripTimeMilliseconds, "<10,<10,>100", []float64{5, 7, 120}, false, true},
		{KindMedianRoundTripTimeMilliseconds, ">=100", []float64{100}, false, true},
		{KindMedianRoundTripTimeMilliseconds, "<=99.5", []float64{99.5}, false, true},
		// ==S matches only if the history is complete since the start.
		{KindPacketLossPercent, "==S,>0%,>0%", []float64{5, 5}, true, true},
		{KindPacketLossPercent, "==S,>0%,>0%", []float64{5, 5}, false, false},
		{KindPacketLossPercent, "==S,>0%,>0%", []float64{0, 5, 5}, true, false},
		{KindPacketLossPercent, "==S,*3*,>0%", []float64{0, 0, 5}, true, true},
	}
	for _, c := range cases {
		p := mustParse(t, c.kind, c.pattern)
		if got := p.Matches(History{Values: c.values, CompleteSinceStart: c.complete}); got != c.want {
			t.Errorf("%s %q on %v (complete %v): %v, want %v", c.kind, c.pattern, c.values, c.complete, got, c.want)
		}
	}
}

// matchesByEnumeration is an independent implementation for comparison with Matches. It tries every
// combination of wildcard lengths.
func matchesByEnumeration(p *Pattern, h History) bool {
	var wildcardIndexes []int
	for i, e := range p.elements {
		if e.wildcardMaximum > 0 {
			wildcardIndexes = append(wildcardIndexes, i)
		}
	}
	lengths := make([]int, len(p.elements))
	var try func(w int) bool
	try = func(w int) bool {
		if w < len(wildcardIndexes) {
			for n := 0; n <= p.elements[wildcardIndexes[w]].wildcardMaximum; n++ {
				lengths[wildcardIndexes[w]] = n
				if try(w + 1) {
					return true
				}
			}
			return false
		}
		total := 0
		for i, e := range p.elements {
			if e.wildcardMaximum == 0 && !e.isStart {
				lengths[i] = 1
			}
			if e.isStart {
				lengths[i] = 0
			}
			total += lengths[i]
		}
		if total > len(h.Values) {
			return false
		}
		position := len(h.Values) - total
		if p.elements[0].isStart && (!h.CompleteSinceStart || position != 0) {
			return false
		}
		for i, e := range p.elements {
			if e.wildcardMaximum == 0 && !e.isStart {
				if !e.accepts(h.Values[position]) {
					return false
				}
			}
			position += lengths[i]
		}
		return true
	}
	return try(0)
}

func TestMatchingAgreesWithEnumerationOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(13))
	pieces := []string{">0%", "==0%", "<20%", ">=50%", "==U", "!=U", "*1*", "*2*", "*3*"}
	for range 20000 {
		var elements []string
		if rng.Intn(5) == 0 {
			elements = append(elements, "==S")
		}
		for n := 1 + rng.Intn(6); n > 0; n-- {
			elements = append(elements, pieces[rng.Intn(len(pieces))])
		}
		elements = append(elements, []string{">0%", "==0%", "<50%"}[rng.Intn(3)])
		p, err := Parse(KindPacketLossPercent, strings.Join(elements, ","))
		if err != nil {
			t.Fatal(err)
		}
		values := make([]float64, rng.Intn(12))
		for i := range values {
			values[i] = []float64{0, 5, 30, 60, 100, U}[rng.Intn(6)]
		}
		h := History{Values: values, CompleteSinceStart: rng.Intn(2) == 0}
		if got, want := p.Matches(h), matchesByEnumeration(p, h); got != want {
			t.Fatalf("%q on %v (complete %v): Matches = %v, oracle = %v", p.Source, values, h.CompleteSinceStart, got, want)
		}
	}
}

// After a gap in the measurements, the daemon does not change an alert while the pattern could still match
// with the unknown minutes before the gap. If the last element does not accept the latest minute, no match is
// possible, and the daemon clears the alert immediately.
func TestCouldMatchWithEarlierMinutes(t *testing.T) {
	for _, c := range []struct {
		pattern  string
		values   []float64
		complete bool
		want     bool
	}{
		{">0%,*12*,>0%,*12*,>0%", []float64{5}, false, true},
		{">0%,*12*,>0%,*12*,>0%", []float64{5, 0, 5}, false, true},
		{">0%,*12*,>0%,*12*,>0%", []float64{5, 0}, false, false},
		{">0%,*12*,>0%,*12*,>0%", []float64{5}, true, false},
		{"==U,==U,==U", []float64{U}, false, true},
		{"==U,==U,==U", []float64{U, 0}, false, false},
		{"==U,==U,==U", []float64{}, false, true},
		{"==S,>0%", []float64{5}, false, false},
		{">0%", []float64{5}, true, true},
	} {
		p := mustParse(t, KindPacketLossPercent, c.pattern)
		h := History{Values: c.values, CompleteSinceStart: c.complete}
		if got := p.CouldMatchWithEarlierMinutes(h); got != c.want {
			t.Errorf("%q on %v (complete %v): CouldMatchWithEarlierMinutes = %v, want %v",
				c.pattern, c.values, c.complete, got, c.want)
		}
	}
}

// couldMatchByEnumeration prepends every combination of up to four minutes to the history and returns true if
// the pattern matches one of the results. Four minutes suffice, because wildcards can match zero minutes and
// the patterns of the test contain at most four comparisons.
func couldMatchByEnumeration(p *Pattern, h History) bool {
	candidates := []float64{0, 5, 30, 60, 100, U}
	var try func(prefix []float64) bool
	try = func(prefix []float64) bool {
		values := append(append([]float64{}, prefix...), h.Values...)
		if p.Matches(History{Values: values, CompleteSinceStart: h.CompleteSinceStart && len(prefix) == 0}) {
			return true
		}
		if h.CompleteSinceStart || len(prefix) == 4 {
			return false
		}
		for _, candidate := range candidates {
			if try(append([]float64{candidate}, prefix...)) {
				return true
			}
		}
		return false
	}
	return try(nil)
}

func TestCouldMatchAgreesWithEnumerationOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(17))
	pieces := []string{">0%", "==0%", "<20%", ">=50%", "==U", "!=U", "*1*", "*2*", "*3*"}
	for range 3000 {
		var elements []string
		if rng.Intn(5) == 0 {
			elements = append(elements, "==S")
		}
		for n := 1 + rng.Intn(3); n > 0; n-- {
			elements = append(elements, pieces[rng.Intn(len(pieces))])
		}
		elements = append(elements, []string{">0%", "==0%", "<50%"}[rng.Intn(3)])
		p, err := Parse(KindPacketLossPercent, strings.Join(elements, ","))
		if err != nil {
			t.Fatal(err)
		}
		values := make([]float64, rng.Intn(6))
		for i := range values {
			values[i] = []float64{0, 5, 30, 60, 100, U}[rng.Intn(6)]
		}
		h := History{Values: values, CompleteSinceStart: rng.Intn(3) == 0}
		if got, want := p.CouldMatchWithEarlierMinutes(h), couldMatchByEnumeration(p, h); got != want {
			t.Fatalf("%q on %v (complete %v): CouldMatchWithEarlierMinutes = %v, oracle = %v",
				p.Source, values, h.CompleteSinceStart, got, want)
		}
		if p.Matches(h) && !p.CouldMatchWithEarlierMinutes(h) {
			t.Fatalf("%q on %v: matches, but CouldMatchWithEarlierMinutes is false", p.Source, values)
		}
	}
}

func TestHistoryMinutesNeeded(t *testing.T) {
	for _, test := range []struct {
		pattern string
		want    int
	}{
		{">0%,*12*,>0%,*12*,>0%", 27},
		{">=10%,*1*,>=10%,*1*,>=10%,*15*", 20},
		{"==S,>0%", 1},
	} {
		if got := mustParse(t, KindPacketLossPercent, test.pattern).HistoryMinutesNeeded(); got != test.want {
			t.Errorf("%q needs %d minutes, want %d", test.pattern, got, test.want)
		}
	}
}

func TestExplain(t *testing.T) {
	for _, test := range []struct {
		kind    Kind
		pattern string
		want    string
	}{
		{KindPacketLossPercent, ">0%", "The pattern matches if the packet loss is higher than 0% in the latest minute."},
		{KindPacketLossPercent, ">=10%", "The pattern matches if the packet loss is at least 10% in the latest minute."},
		{KindPacketLossPercent, "<2.5%", "The pattern matches if the packet loss is lower than 2.5% in the latest minute."},
		{KindPacketLossPercent, "<=5%", "The pattern matches if the packet loss is at most 5% in the latest minute."},
		{KindPacketLossPercent, "==100%", "The pattern matches if the packet loss is exactly 100% in the latest minute."},
		{KindPacketLossPercent, "!=0%", "The pattern matches if the packet loss is different from 0% in the latest minute."},
		{KindMedianRoundTripTimeMilliseconds, ">100", "The pattern matches if the median round-trip time is longer than 100 ms in the latest minute."},
		{KindMedianRoundTripTimeMilliseconds, "<=7.5", "The pattern matches if the median round-trip time is at most 7.5 ms in the latest minute."},

		{KindPacketLossPercent, "==U", "The pattern never matches, because Deriba does not evaluate minutes with an unknown packet loss."},
		{KindPacketLossPercent, ">5%,==U", "The pattern never matches, because Deriba does not evaluate minutes with an unknown packet loss."},
		{KindPacketLossPercent, "!=U", "The pattern matches if the packet loss is known in the latest minute."},
		{KindMedianRoundTripTimeMilliseconds, "==U", "The pattern matches if all pings were lost in the latest minute."},
		{KindMedianRoundTripTimeMilliseconds, "!=U", "The pattern matches if the target responded to at least one ping in the latest minute."},

		// Consecutive equal conditions are described once, with their number.
		{KindPacketLossPercent, ">0%,>0%,>0%", "The pattern matches if the packet loss is higher than 0% in all of the latest 3 minutes."},
		{KindMedianRoundTripTimeMilliseconds, "<100,<100,<100,>100,>100,>100",
			"The pattern matches if the latest minutes are, in chronological order, 3 minutes with a median round-trip time shorter than 100 ms and 3 minutes with a median round-trip time longer than 100 ms."},
		{KindMedianRoundTripTimeMilliseconds, "!=U,==U,==U",
			"The pattern matches if the latest minutes are, in chronological order, a minute in which the target responded to at least one ping and 2 minutes in which all pings were lost."},

		{KindPacketLossPercent, ">5%,>5%,*3*,<1%",
			"The pattern matches if the latest minutes are, in chronological order, 2 minutes with a packet loss higher than 5%, up to 3 minutes with any value and a minute with a packet loss lower than 1%."},
		{KindPacketLossPercent, ">=10%,*1*,>=10%,*15*",
			"The pattern matches if the latest minutes are, in chronological order, a minute with a packet loss of at least 10%, up to 1 minute with any value, a minute with a packet loss of at least 10% and up to 15 minutes with any value."},

		{KindPacketLossPercent, "==S,==0%", "The pattern matches if the packet loss is exactly 0% in the first minute of the measurements."},
		{KindPacketLossPercent, "==S,>10%,>10%", "The pattern matches if the packet loss is higher than 10% in all of the first 2 minutes of the measurements."},
		{KindPacketLossPercent, "==S,*3*,!=U,>0%",
			"The pattern matches if all minutes since the beginning of the measurements are, in chronological order, up to 3 minutes with any value, a minute with a known packet loss and a minute with a packet loss higher than 0%."},
	} {
		if got := mustParse(t, test.kind, test.pattern).Explain(); got != test.want {
			t.Errorf("%s %q:\ngot  %s\nwant %s", test.kind, test.pattern, got, test.want)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(">0%,*12*,>0%")
	f.Add("==S,<10")
	f.Fuzz(func(t *testing.T, text string) {
		for _, kind := range []Kind{KindPacketLossPercent, KindMedianRoundTripTimeMilliseconds} {
			p, err := Parse(kind, text)
			if err != nil {
				continue
			}
			_ = p.Explain()
			h := History{Values: []float64{0, 5, U, 100}, CompleteSinceStart: true}
			if p.Matches(h) != matchesByEnumeration(p, h) {
				t.Fatalf("%q disagrees with the oracle", text)
			}
		}
	})
}
