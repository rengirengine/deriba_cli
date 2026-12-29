package chart

import (
	"math"
	"slices"
	"testing"

	"deriba/internal/history"
)

func TestLossColorsFollowSmokePing(t *testing.T) {
	for _, c := range []struct {
		lossPercent float64
		want        string
	}{
		{lossPercent: 0, want: "#26ff00"},
		{lossPercent: 0.1, want: "#00b8ff"},
		{lossPercent: 5, want: "#00b8ff"},
		{lossPercent: 10, want: "#0059ff"},
		{lossPercent: 15, want: "#5e00ff"},
		{lossPercent: 20, want: "#7e00ff"},
		{lossPercent: 25, want: "#dd00ff"},
		{lossPercent: 50, want: "#dd00ff"},
		{lossPercent: 50.1, want: "#ff0000"},
		{lossPercent: 100, want: "#ff0000"},
	} {
		if got := colorOfLoss(c.lossPercent).hex; got != c.want {
			t.Errorf("color of a loss of %v%% = %s, want %s", c.lossPercent, got, c.want)
		}
	}
}

func markTexts(lossPercents []float64, columnCount int) []string {
	var rows []history.Row
	for _, lossPercent := range lossPercents {
		rows = append(rows, unansweredRow(syntheticStart, lossPercent))
	}
	var texts []string
	for _, mark := range lossMarks(rows, columnCount) {
		texts = append(texts, mark.text)
	}
	return texts
}

func TestLossMarks(t *testing.T) {
	lossPercents := []float64{math.NaN(), 0, 0.1, 5, 5.1, 45, 45.1, 99.9, 100}
	want := []string{"", "", "1", "1", "2", "9", "+", "+", "×"}
	if got := markTexts(lossPercents, len(lossPercents)); !slices.Equal(got, want) {
		t.Errorf("marks of the losses %v = %q, want %q", lossPercents, got, want)
	}
	// Columns that cover several rows show the highest packet loss.
	if got := markTexts([]float64{0, 30, 10, math.NaN(), 0, 0}, 2); !slices.Equal(got, []string{"6", ""}) {
		t.Errorf("marks of three rows in each column = %q, want 6 and an empty one", got)
	}
	// Rows that cover several columns repeat their mark.
	if got := markTexts([]float64{20, 0, 0.1, math.NaN(), 100}, 10); !slices.Equal(got, []string{"4", "4", "", "", "1", "1", "", "", "×", "×"}) {
		t.Errorf("marks of rows that fill two columns = %q", got)
	}
	// This is the default size of a chart of three hours.
	if got := markTexts(slices.Repeat([]float64{100}, 60), 72); !slices.Equal(got, slices.Repeat([]string{"×"}, 72)) {
		t.Errorf("marks of 60 rows with a total loss = %q, want a cross in each of 72 columns", got)
	}
}

func TestDescribeLossMarks(t *testing.T) {
	digits := "The digits below the time axis represent the highest packet loss in steps of 5%. " +
		"For example, the digit 2 stands for a loss of more than 5% and at most 10%."
	for _, c := range []struct {
		marks   []lossMark
		inColor bool
		want    []string
	}{
		{marks: []lossMark{{}, {}}, inColor: true, want: nil},
		{marks: []lossMark{{}, {text: "3"}}, want: []string{digits}},
		{marks: []lossMark{{text: "+"}}, want: []string{"The plus sign below the time axis stands for a packet loss of more than 45%."}},
		{marks: []lossMark{{text: "×"}}, want: []string{"The cross below the time axis stands for a packet loss of 100%."}},
		{
			marks: []lossMark{{text: "+"}, {text: "×"}},
			want:  []string{"The plus sign below the time axis stands for a packet loss of more than 45% and the cross for a loss of 100%."},
		},
		{marks: []lossMark{{text: "9"}, {text: "+"}}, want: []string{digits, "The plus sign stands for a loss of more than 45%."}},
		{marks: []lossMark{{text: "1"}, {text: "×"}}, want: []string{digits, "The cross stands for a loss of 100%."}},
		{
			marks:   []lossMark{{text: "+"}, {text: "×"}, {text: "2"}},
			inColor: true,
			want: []string{
				digits,
				"The plus sign stands for a loss of more than 45% and the cross for a loss of 100%.",
				"The line is green in periods without lost pings and otherwise has the color of the mark below it.",
			},
		},
	} {
		if got := describeLossMarks(c.marks, c.inColor); !slices.Equal(got, c.want) {
			t.Errorf("describeLossMarks(%v) = %q, want %q", c.marks, got, c.want)
		}
	}
}
