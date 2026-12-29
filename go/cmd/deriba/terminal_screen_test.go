package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// emulatedTerminal implements the escape sequences that terminalScreen uses, and wraps long lines. It returns
// an error for other sequences.
type emulatedTerminal struct {
	size windowSize
	// lines contains all lines since the start. The window shows the last ones.
	lines        [][]rune
	cursorLine   int
	cursorColumn int
}

func newEmulatedTerminal(size windowSize) *emulatedTerminal {
	return &emulatedTerminal{size: size, lines: [][]rune{nil}}
}

func (terminal *emulatedTerminal) screen() *terminalScreen {
	return &terminalScreen{writer: terminal, readSize: func() windowSize { return terminal.size }}
}

func (terminal *emulatedTerminal) Write(data []byte) (int, error) {
	text := string(data)
	for text != "" {
		var count int
		switch {
		case strings.HasPrefix(text, eraseToEndOfLine):
			terminal.eraseToEndOfLine()
			text = strings.TrimPrefix(text, eraseToEndOfLine)
		case strings.HasPrefix(text, eraseToEndOfScreen):
			terminal.eraseToEndOfLine()
			terminal.lines = terminal.lines[:terminal.cursorLine+1]
			text = strings.TrimPrefix(text, eraseToEndOfScreen)
		case strings.HasPrefix(text, "\x1b"):
			_, err := fmt.Sscanf(text, "\x1b[%dA", &count)
			if err != nil {
				return 0, fmt.Errorf("the terminal does not know the sequence at the start of %q", text)
			}
			// The cursor cannot move above the window.
			terminal.cursorLine = max(terminal.cursorLine-count, terminal.firstVisibleLine())
			text = strings.TrimPrefix(text, fmt.Sprintf("\x1b[%dA", count))
		default:
			character := []rune(text)[0]
			terminal.write(character)
			text = strings.TrimPrefix(text, string(character))
		}
	}
	return len(data), nil
}

func (terminal *emulatedTerminal) firstVisibleLine() int {
	return max(0, len(terminal.lines)-terminal.size.lines)
}

func (terminal *emulatedTerminal) eraseToEndOfLine() {
	line := terminal.lines[terminal.cursorLine]
	terminal.lines[terminal.cursorLine] = line[:min(len(line), terminal.cursorColumn)]
}

func (terminal *emulatedTerminal) write(character rune) {
	switch character {
	case '\r':
		terminal.cursorColumn = 0
		return
	case '\n':
		terminal.startNextLine()
		return
	}
	if terminal.cursorColumn == terminal.size.columns {
		terminal.startNextLine()
	}
	line := terminal.lines[terminal.cursorLine]
	for len(line) <= terminal.cursorColumn {
		line = append(line, ' ')
	}
	line[terminal.cursorColumn] = character
	terminal.lines[terminal.cursorLine] = line
	terminal.cursorColumn++
}

func (terminal *emulatedTerminal) startNextLine() {
	terminal.cursorLine++
	terminal.cursorColumn = 0
	if terminal.cursorLine == len(terminal.lines) {
		terminal.lines = append(terminal.lines, nil)
	}
}

// resize wraps the existing lines for the new width. The cursor remains at the end.
func (terminal *emulatedTerminal) resize(size windowSize) {
	lines := terminal.lines
	terminal.size = size
	terminal.lines = [][]rune{nil}
	terminal.cursorLine = 0
	terminal.cursorColumn = 0
	for lineIndex, line := range lines {
		if lineIndex > 0 {
			terminal.write('\n')
		}
		for _, character := range line {
			terminal.write(character)
		}
	}
}

// requireText compares all lines since the start, without trailing spaces.
func (terminal *emulatedTerminal) requireText(t *testing.T, want string) {
	t.Helper()
	var lines []string
	for _, line := range terminal.lines {
		lines = append(lines, strings.TrimRight(string(line), " "))
	}
	if got := strings.TrimRight(strings.Join(lines, "\n"), "\n"); got != want {
		t.Errorf("the terminal contains:\n%s\nwant:\n%s", got, want)
	}
}

func TestTerminalScreenReplacesItsLines(t *testing.T) {
	terminal := newEmulatedTerminal(windowSize{lines: 10, columns: 40})
	fmt.Fprintln(terminal, "a line above")
	screen := terminal.screen()
	screen.draw([]string{"one", "two and more", "three"})
	terminal.requireText(t, "a line above\none\ntwo and more\nthree")
	screen.draw([]string{"four", "five"})
	terminal.requireText(t, "a line above\nfour\nfive")
	// Terminals print "^C" when the user presses Control-C.
	fmt.Fprint(terminal, "^C")
	screen.clear()
	fmt.Fprintln(terminal, "a line below")
	terminal.requireText(t, "a line above\na line below")
	screen.clear()
	terminal.requireText(t, "a line above\na line below")
}

// Lines that do not fit into the window must be omitted, because the cursor could not return to the first
// one.
func TestTerminalScreenInASmallWindow(t *testing.T) {
	terminal := newEmulatedTerminal(windowSize{lines: 4, columns: 10})
	screen := terminal.screen()
	for number := range 5 {
		screen.draw([]string{"0123456789", "short", fmt.Sprintf("number %d", number), "hidden", "hidden"})
	}
	terminal.requireText(t, "012345678\nshort\nnumber 4")
	terminal.resize(windowSize{lines: 1, columns: 1})
	screen.draw([]string{"0123456789"})
	screen.draw([]string{"0123456789"})
}

// After the user makes the window narrower, the wrapped lines must not remain above the new ones.
func TestTerminalScreenAfterAResize(t *testing.T) {
	terminal := newEmulatedTerminal(windowSize{lines: 12, columns: 40})
	fmt.Fprintln(terminal, "above")
	screen := terminal.screen()
	lines := []string{"0123456789012345678901234567890", "", "short"}
	screen.draw(lines)
	terminal.resize(windowSize{lines: 12, columns: 12})
	terminal.requireText(t, "above\n012345678901\n234567890123\n4567890\n\nshort")
	screen.draw(lines)
	terminal.requireText(t, "above\n01234567890\n\nshort")
	terminal.resize(windowSize{lines: 12, columns: 40})
	screen.draw(lines)
	terminal.requireText(t, "above\n0123456789012345678901234567890\n\nshort")
}

func TestOutputsThatAreNotATerminal(t *testing.T) {
	file, err := os.Create(t.TempDir() + "/output")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	environment := func(string) string { return "" }
	for _, output := range []*os.File{file, device} {
		if screen := newTerminalScreen(&invocation{environment: environment, stdout: output}); screen != nil {
			t.Errorf("%s was used as a terminal", output.Name())
		}
	}
	if screen := newTerminalScreen(&invocation{environment: environment, stdout: &strings.Builder{}}); screen != nil {
		t.Error("a buffer was used as a terminal")
	}
}
