package config

// This file parses the SmokePing language (Config::Grammar) into a tree of sections without interpreting the
// variables. The language has these kinds of lines:
//
//	*** Section ***          top-level section
//	+ Name / ++ Name ...     nested subsection (the number of '+' characters is its depth)
//	name = value             variable, continued on the next line when the line ends in \ (the lines are joined with one space)
//	cell "quoted cell" ...   table row (Database archives, Presentation ranges)
//	... # comment            comment from the first '#' to the end of the line, as in SmokePing
//	@include file            inclusion of a file, with a relative path resolved from the including file
//	@define NAME text        replacement of NAME with text in all following lines

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

type rawVariable struct {
	name     string
	value    string // without surrounding spaces
	position Position
}

type rawRow struct {
	cells    []string
	position Position
}

type rawNode struct {
	name      string
	position  Position
	variables []rawVariable
	rows      []rawRow
	children  []*rawNode
}

type rawConfiguration struct {
	sections []*rawNode
	files    []string
}

// These patterns are applied after continuation lines are joined and @define names are replaced.
var (
	sectionLine    = regexp.MustCompile(`^\*\*\*\s*(.*?)\s*\*\*\*$`)
	subsectionLine = regexp.MustCompile(`^(\++)\s*(.*)$`)
	variableLine   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*=\s*(.*)$`)
)

// defineDirective also matches "@define" without arguments, but not "@defined".
var defineDirective = regexp.MustCompile(`^@define(\s|$)`)

var validSectionName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

var knownSections = []string{"General", "Database", "Presentation", "Probes", "Alerts", "Slaves", "Targets", "InfluxDB"}

const maximumIncludeDepth = 32

// textDefinition is an @define directive.
type textDefinition struct {
	name        string
	replacement string
}

// rawParser reads a file and its @include files. It collects all errors instead of stopping at the first one.
type rawParser struct {
	readFile      func(path string) ([]byte, error)
	definitions   []textDefinition // in the order of the file
	includeStack  []string         // the files that are currently being read, outermost first
	configuration *rawConfiguration
	// sectionPath contains the current section at each depth. Index 0 is the top-level section. An entry is nil
	// if a subsection skipped its depth.
	sectionPath []*rawNode
	// lineHasComment is true if a comment was removed from the current line.
	lineHasComment bool
	diagnostics    []Diagnostic
}

// parseRaw parses configuration text. The name appears as the file name in positions, and relative @include
// paths are resolved from its directory.
func parseRaw(name string, content []byte, readFile func(path string) ([]byte, error)) (*rawConfiguration, error) {
	parser := &rawParser{
		readFile:      readFile,
		configuration: &rawConfiguration{},
	}
	parser.parseFile(name, content)
	if len(parser.diagnostics) > 0 {
		return nil, &Error{Errors: parser.diagnostics}
	}
	return parser.configuration, nil
}

func (parser *rawParser) fail(position Position, format string, arguments ...any) {
	parser.diagnostics = append(parser.diagnostics, newDiagnostic(position, format, arguments...))
}

func (parser *rawParser) parseFile(name string, content []byte) {
	parser.configuration.files = append(parser.configuration.files, name)
	parser.includeStack = append(parser.includeStack, filepath.Clean(name))
	defer parser.leaveFile()

	lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	lineIndex := 0
	for lineIndex < len(lines) {
		position := Position{File: name, Line: lineIndex + 1}
		firstLine, hasComment := removeComment(lines[lineIndex])
		if firstLine == "" {
			lineIndex++
			continue
		}
		line, continuationCount, complete := joinContinuedLines(firstLine, lines[lineIndex+1:])
		if !complete {
			parser.fail(position, "the file ends with a backslash (\\), which must be followed by another line. Remove the backslash")
			return
		}
		lineIndex += 1 + continuationCount
		// The joined line can be empty if a backslash is followed by an empty line.
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parser.lineHasComment = hasComment
		parser.parseLine(line, position)
	}
}

func (parser *rawParser) leaveFile() {
	parser.includeStack = parser.includeStack[:len(parser.includeStack)-1]
}

// removeComment cuts the line at the first '#', as SmokePing does. Quotes and backslashes do not protect a
// '#', and a backslash inside the comment does not continue the line. The second result is true if there was
// a comment.
func removeComment(line string) (string, bool) {
	textBeforeComment, _, hasComment := strings.Cut(line, "#")
	return strings.TrimSpace(textBeforeComment), hasComment
}

// joinContinuedLines appends the following lines as long as the line ends in a backslash. It returns the
// joined line and the number of appended lines, or false if the file ends within a continuation.
//
// Like SmokePing, it replaces the backslash and the line break with one space, which keeps the entries of a
// continued list separated. SmokePing does not remove comments from continuation lines, so a '#' there is
// part of the value.
func joinContinuedLines(firstLine string, followingLines []string) (string, int, bool) {
	line := firstLine
	continuationCount := 0
	for {
		head := strings.TrimRight(line, " \t")
		if !strings.HasSuffix(head, `\`) {
			return line, continuationCount, true
		}
		if continuationCount >= len(followingLines) {
			return "", 0, false
		}
		line = strings.TrimRight(head[:len(head)-1], " \t") + " " + strings.TrimSpace(followingLines[continuationCount])
		continuationCount++
	}
}

// parseLine expects a trimmed line whose continuation lines are already joined.
func (parser *rawParser) parseLine(text string, position Position) {
	if defineDirective.MatchString(text) {
		parser.define(text, position)
		return
	}
	for _, definition := range parser.definitions {
		text = strings.ReplaceAll(text, definition.name, definition.replacement)
	}
	switch {
	case strings.HasPrefix(text, "@include"):
		parser.include(strings.TrimSpace(strings.TrimPrefix(text, "@include")), position)
	case strings.HasPrefix(text, "@"):
		parser.fail(position, "unknown directive %q. The available directives are @include and @define", strings.Fields(text)[0])
	case sectionLine.MatchString(text):
		parser.openSection(sectionLine.FindStringSubmatch(text)[1], position)
	case subsectionLine.MatchString(text):
		match := subsectionLine.FindStringSubmatch(text)
		parser.openSubsection(len(match[1]), strings.TrimSpace(match[2]), position)
	case variableLine.MatchString(text):
		match := variableLine.FindStringSubmatch(text)
		parser.addVariable(match[1], strings.TrimSpace(match[2]), position)
	default:
		parser.addRow(text, position)
	}
}

// define parses `@define NAME text`. Any whitespace may separate the name from the text, as in SmokePing.
func (parser *rawParser) define(text string, position Position) {
	fields := strings.Fields(strings.TrimPrefix(text, "@define"))
	if len(fields) < 2 {
		parser.fail(position, "@define requires a name and the text that replaces the name, as in `@define NAME text`")
		return
	}
	afterName := strings.TrimSpace(strings.TrimPrefix(text, "@define"))[len(fields[0]):]
	definition := textDefinition{
		name:        fields[0],
		replacement: strings.TrimSpace(afterName),
	}
	parser.definitions = append(parser.definitions, definition)
}

func (parser *rawParser) addVariable(name string, value string, position Position) {
	if len(parser.sectionPath) == 0 {
		parser.fail(position, "the setting %q is above the first section. Move it below a line such as *** General ***", name)
		return
	}
	node := parser.sectionPath[len(parser.sectionPath)-1]
	variable := rawVariable{
		name:     name,
		value:    value,
		position: position,
	}
	node.variables = append(node.variables, variable)
}

func (parser *rawParser) addRow(text string, position Position) {
	cells, err := splitTableCells(text)
	if err != nil && parser.lineHasComment {
		parser.fail(position, "%v. Deriba ignores the text after #, even between quotation marks", err)
		return
	}
	if err != nil {
		parser.fail(position, "%v", err)
		return
	}
	if len(parser.sectionPath) == 0 {
		parser.fail(position, "the line %q is above the first section. Begin comments with # and sections with a line such as *** General ***", text)
		return
	}
	node := parser.sectionPath[len(parser.sectionPath)-1]
	row := rawRow{
		cells:    cells,
		position: position,
	}
	node.rows = append(node.rows, row)
}

// include resolves relative paths from the directory of the including file.
func (parser *rawParser) include(includedPath string, position Position) {
	if includedPath == "" {
		parser.fail(position, "@include requires the path of a file, as in `@include targets.conf`")
		return
	}
	if !filepath.IsAbs(includedPath) {
		includedPath = filepath.Join(filepath.Dir(position.File), includedPath)
	}
	cleanPath := filepath.Clean(includedPath)
	if slices.Contains(parser.includeStack, cleanPath) {
		parser.fail(position, "the file %s includes itself. The files include each other in the order %s, %s",
			cleanPath, strings.Join(parser.includeStack, ", "), cleanPath)
		return
	}
	if len(parser.includeStack) > maximumIncludeDepth {
		parser.fail(position, "more than %d files include each other one after the other. Include the files directly in the first one",
			maximumIncludeDepth)
		return
	}
	content, err := parser.readFile(includedPath)
	if err != nil {
		parser.fail(position, "cannot read the included file %s: %v", includedPath, err)
		return
	}
	parser.parseFile(includedPath, content)
}

// openSection starts a *** section ***. For an unknown or duplicate section, it opens a section outside the
// tree. Otherwise, each line of that section would cause another error.
func (parser *rawParser) openSection(name string, position Position) {
	section := &rawNode{
		name:     name,
		position: position,
	}
	parser.sectionPath = []*rawNode{section}
	if !slices.Contains(knownSections, name) {
		parser.fail(position, "unknown section %q%s. The available sections are %s",
			name, suggest.DidYouMean(name, knownSections), textfmt.JoinWithConjunction(knownSections, "and"))
		return
	}
	for _, earlierSection := range parser.configuration.sections {
		if earlierSection.name == name {
			parser.fail(position, "the section %s already exists at %v. Combine the two sections", name, earlierSection.position)
			return
		}
	}
	parser.configuration.sections = append(parser.configuration.sections, section)
}

// openSubsection starts a subsection. The depth is the number of + characters. Like openSection, it opens an
// invalid or duplicate section outside the tree, so that the following lines do not cause additional errors.
func (parser *rawParser) openSubsection(depth int, name string, position Position) {
	if len(parser.sectionPath) == 0 {
		parser.fail(position, "the subsection %q is above the first section. Move it below a line such as *** Targets ***", name)
		return
	}
	node := &rawNode{
		name:     name,
		position: position,
	}
	path := parser.sectionPath[:min(depth, len(parser.sectionPath))]
	parentDepth := len(path) - 1
	for path[parentDepth] == nil {
		parentDepth--
	}
	parent := path[parentDepth]
	for len(path) < depth {
		path = append(path, nil)
	}
	parser.sectionPath = append(path, node)
	if name == "" {
		parser.fail(position, "the subsection does not have a name. Write the name after the plus sign, as in `+ Home`")
		return
	}
	if !validSectionName.MatchString(name) {
		parser.fail(position, "the section name %q is not valid. Use only letters, digits, hyphens and underscores", name)
		return
	}
	if depth > parentDepth+1 {
		parser.fail(position, "the section %q skips a level. Begin the line with %s",
			strings.Repeat("+", depth)+" "+name, strings.Repeat("+", parentDepth+1))
		return
	}
	for _, sibling := range parent.children {
		if sibling.name == name {
			parser.fail(position, "the section %q already exists at %v. Choose a different name", name, sibling.position)
			return
		}
	}
	parent.children = append(parent.children, node)
}

// splitTableCells splits a table row at spaces and tabs. Quoted text may contain spaces. A backslash escapes
// the next byte, except within single quotes.
func splitTableCells(line string) ([]string, error) {
	var cells []string
	i := 0
	for {
		for i < len(line) && isCellSeparator(line[i]) {
			i++
		}
		if i >= len(line) {
			return cells, nil
		}
		var cell strings.Builder
		for i < len(line) && !isCellSeparator(line[i]) {
			var err error
			switch line[i] {
			case '"':
				i, err = readDoubleQuoted(line, i, &cell)
			case '\'':
				i, err = readSingleQuoted(line, i, &cell)
			case '\\':
				i = readEscaped(line, i, &cell)
			default:
				cell.WriteByte(line[i])
				i++
			}
			if err != nil {
				return nil, err
			}
		}
		cells = append(cells, cell.String())
	}
}

func isCellSeparator(character byte) bool {
	return character == ' ' || character == '\t'
}

// readDoubleQuoted appends the quoted text that starts at line[start] to cell and removes the escapes. It
// returns the index after the closing quote.
func readDoubleQuoted(line string, start int, cell *strings.Builder) (int, error) {
	i := start + 1
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			cell.WriteByte(line[i+1])
			i += 2
			continue
		}
		if line[i] == '"' {
			return i + 1, nil
		}
		cell.WriteByte(line[i])
		i++
	}
	return 0, fmt.Errorf("the closing quotation mark (\") is missing in the line %q", line)
}

// readSingleQuoted appends the quoted text that starts at line[start] to cell. It returns the index after the
// closing quote.
func readSingleQuoted(line string, start int, cell *strings.Builder) (int, error) {
	quotedLength := strings.IndexByte(line[start+1:], '\'')
	if quotedLength < 0 {
		return 0, fmt.Errorf("the closing quotation mark (') is missing in the line %q", line)
	}
	cell.WriteString(line[start+1 : start+1+quotedLength])
	return start + 1 + quotedLength + 1, nil
}

// readEscaped appends the byte after the backslash at line[start] to cell and returns the index after it. A
// backslash at the end of the line is copied unchanged.
func readEscaped(line string, start int, cell *strings.Builder) int {
	if start+1 < len(line) {
		cell.WriteByte(line[start+1])
		return start + 2
	}
	cell.WriteByte('\\')
	return start + 1
}
