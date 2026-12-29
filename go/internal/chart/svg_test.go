package chart

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// text includes the text of the child elements.
type svgElement struct {
	name       string
	attributes map[string]string
	text       string
}

// parseSVG returns the elements in the order of their start tags. The test fails if the document is not
// well-formed.
func parseSVG(t *testing.T, document []byte) []svgElement {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(document))
	var elements []svgElement
	var openIndexes []int
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return elements
		}
		if err != nil {
			t.Fatalf("SVG is not well-formed XML: %v", err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			attributes := map[string]string{}
			for _, attribute := range token.Attr {
				attributes[attribute.Name.Local] = attribute.Value
			}
			elements = append(elements, svgElement{name: token.Name.Local, attributes: attributes})
			openIndexes = append(openIndexes, len(elements)-1)
		case xml.EndElement:
			openIndexes = openIndexes[:len(openIndexes)-1]
		case xml.CharData:
			for _, index := range openIndexes {
				elements[index].text += string(token)
			}
		}
	}
}

// svgTexts returns the contents of the text elements with this class.
func svgTexts(elements []svgElement, class string) []string {
	var texts []string
	for _, element := range elements {
		if element.name == "text" && slices.Contains(strings.Fields(element.attributes["class"]), class) {
			texts = append(texts, element.text)
		}
	}
	return texts
}

func TestSVGChart(t *testing.T) {
	var out bytes.Buffer
	subject := Subject{
		Title:     "A <&> B",
		Host:      "1.1.1.1",
		Noun:      "target",
		ProbeName: "ICMP",
		Interval:  time.Second,
		Series:    syntheticSeries(),
	}
	if err := RenderSVG(&out, subject); err != nil {
		t.Fatal(err)
	}
	elements := parseSVG(t, out.Bytes())
	grays := map[string]int{}
	medianColors := map[string]int{}
	for _, element := range elements {
		switch element.attributes["class"] {
		case "smoke":
			grays[element.attributes["fill"]]++
		case "median":
			medianColors[element.attributes["stroke"]]++
		}
	}
	// Each of the ten rows with round-trip times has ten bands, listed from the outermost to the innermost one.
	for _, gray := range []string{"#dddddd", "#cacaca", "#b7b7b7", "#a4a4a4", "#919191", "#7e7e7e", "#6b6b6b", "#585858", "#454545", "#323232"} {
		if grays[gray] != 10 {
			t.Errorf("%d smoke bands in %s, want 10 (bands: %v)", grays[gray], gray, grays)
		}
	}
	if medianColors["#26ff00"] != 7 || medianColors["#5e00ff"] != 3 {
		t.Errorf("median colors %v: want green for seven rows without loss and violet for three with 15%%", medianColors)
	}
	if !strings.Contains(out.String(), "A &lt;&amp;&gt; B") {
		t.Fatal("title must be escaped")
	}
	if got := svgTexts(elements, "subtitle"); !slices.Equal(got, []string{"Round-trip times to 1.1.1.1 in ms, Tue Nov 14 2023 22:13 to 23:13 UTC"}) {
		t.Errorf("subtitle %q", got)
	}
	// The plot has space for 133 characters, which results in a tick every 5 minutes.
	quietTexts := svgTexts(elements, "quiet")
	for _, time := range []string{"22:15", "22:20", "22:25", "22:55", "23:00", "23:05", "23:10"} {
		if !slices.Contains(quietTexts, time) {
			t.Errorf("SVG lacks the time %s in %q", time, quietTexts)
		}
	}
	// Row 5 covers 7 columns of 10 pixels, and rows 9 to 11 cover 20 columns.
	if got := strings.Join(svgTexts(elements, "mark"), ""); got != strings.Repeat("×", 7)+strings.Repeat("3", 20) {
		t.Errorf("lost pings %q, want 7 crosses for row 5 and 20 times 3 for rows 9 to 11", got)
	}
	if !strings.Contains(out.String(), ">35.0 ms</text>") {
		t.Errorf("SVG lacks the latest median")
	}
	caption := strings.Join(svgTexts(elements, "caption"), " ")
	for _, want := range []string{
		"The line represents the median round-trip time in periods of 5 minutes, which averaged 21.0 ms and was 35.0 ms at the end.",
		"The gray bands around the line represent the spread of the round-trip times and are darkest close to the median.",
		"The line is green in periods without lost pings and otherwise has the color of the mark below it.",
		"Deriba measures this target every second with the probe ICMP.",
	} {
		if !strings.Contains(caption, want) {
			t.Errorf("caption lacks %q:\n%s", want, caption)
		}
	}
}
