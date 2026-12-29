package main

// This file redraws the table of `deriba live` in place.

import (
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"
)

// Escape sequences that all terminals since the VT100 support.
const (
	eraseToEndOfLine   = "\x1b[K"
	eraseToEndOfScreen = "\x1b[J"
)

// terminalScreen is the area of a terminal in which lines are redrawn. The cursor is always at the start of
// the line below them.
type terminalScreen struct {
	writer     io.Writer
	readSize   func() windowSize
	drawnLines []string
}

// windowSize is the size of the terminal window in characters.
type windowSize struct {
	lines   int
	columns int
}

// defaultWindowSize is used if the terminal does not report its size.
var defaultWindowSize = windowSize{lines: 24, columns: 80}

// newTerminalScreen returns nil if standard output is not a terminal, or if the terminal cannot move its
// cursor.
func newTerminalScreen(invocation *invocation) *terminalScreen {
	terminal, isFile := invocation.stdout.(*os.File)
	if !isFile || invocation.environment("TERM") == "dumb" {
		return nil
	}
	_, err := readWindowSize(terminal)
	if err != nil {
		return nil
	}
	readSize := func() windowSize {
		size, err := readWindowSize(terminal)
		if err != nil {
			return defaultWindowSize
		}
		return size
	}
	return &terminalScreen{writer: terminal, readSize: readSize}
}

// readWindowSize returns an error if the file is not a terminal.
func readWindowSize(terminal *os.File) (windowSize, error) {
	// This struct corresponds to winsize in C.
	var systemSize struct {
		lines   uint16
		columns uint16
		width   uint16
		height  uint16
	}
	_, _, errorNumber := syscall.Syscall(syscall.SYS_IOCTL, terminal.Fd(), syscall.TIOCGWINSZ,
		uintptr(unsafe.Pointer(&systemSize)))
	if errorNumber != 0 {
		return windowSize{}, fmt.Errorf("reading the size of the terminal: %w", errorNumber)
	}
	if systemSize.lines == 0 || systemSize.columns == 0 {
		return defaultWindowSize, nil
	}
	return windowSize{lines: int(systemSize.lines), columns: int(systemSize.columns)}, nil
}

// draw replaces the drawn lines. It omits the lines that do not fit into the window, because the cursor
// cannot return to lines outside it. It writes everything in one call to avoid flickering.
func (screen *terminalScreen) draw(lines []string) {
	size := screen.readSize()
	var frame strings.Builder
	frame.WriteString(screen.returnToFirstLine(size))
	screen.drawnLines = nil
	for _, line := range lines[:min(len(lines), size.lines-1)] {
		visibleLine := firstCharacters(line, size.columns-1)
		frame.WriteString(visibleLine + eraseToEndOfLine + "\n")
		screen.drawnLines = append(screen.drawnLines, visibleLine)
	}
	frame.WriteString(eraseToEndOfScreen)
	fmt.Fprint(screen.writer, frame.String())
}

// clear removes the drawn lines.
func (screen *terminalScreen) clear() {
	fmt.Fprint(screen.writer, screen.returnToFirstLine(screen.readSize())+eraseToEndOfScreen)
	screen.drawnLines = nil
}

// returnToFirstLine returns the escape sequence that moves the cursor to the start of the first drawn line.
// If the user has made the window narrower, the terminal has wrapped the drawn lines, so each of them can
// occupy several lines.
func (screen *terminalScreen) returnToFirstLine(size windowSize) string {
	height := 0
	for _, line := range screen.drawnLines {
		height += max(1, (utf8.RuneCountInString(line)+size.columns-1)/size.columns)
	}
	if height == 0 {
		return ""
	}
	return fmt.Sprintf("\r\x1b[%dA", height)
}

func firstCharacters(text string, count int) string {
	characters := []rune(text)
	return string(characters[:min(len(characters), count)])
}
