package wiki

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Audience determines which pages and which of their parts are included.
type Audience int

const (
	// Everyone reads all pages and all parts except those for the App Store.
	Everyone Audience = iota
	// AppUsers read the pages with `app: yes`, without the parts for the command line.
	AppUsers
	// AppStoreUsers read the same pages as AppUsers. The app from the App Store makes fewer repairs, and Apple
	// does not allow it to mention a website that sells Deriba.
	AppStoreUsers
)

// audiencesOfParts maps the name of each marker to the audiences that read the marked part.
var audiencesOfParts = map[string][]Audience{
	"command line":  {Everyone},
	"app store":     {AppStoreUsers},
	"not app store": {Everyone, AppUsers},
}

var (
	// If a marker is on its own line, an empty line remains, which separates the surrounding paragraphs.
	part         = regexp.MustCompile(`(?s)<!-- ([a-z ]+) -->(.*?)<!-- end -->`)
	numberedItem = regexp.MustCompile(`^\d+\. `)
	span         = regexp.MustCompile("`([^`]+)`" + `|\*\*([^*]+)\*\*|\[([^\]]+)\]\(([^)\s]+)\)`)
	notInAnchor  = regexp.MustCompile(`[^a-z0-9 _-]`)
	// The texts must contain words or plain punctuation instead of these characters.
	forbidden = regexp.MustCompile(`[→←⇒≠≤≥·—–…“”‘’]`)
)

// Read parses the Markdown files of a directory. It checks the links only for Everyone.
func Read(directory string, audience Audience) ([]Page, error) {
	files, err := filepath.Glob(filepath.Join(directory, "*.md"))
	if err != nil {
		return nil, err
	}
	var pages []Page
	for _, file := range files {
		if filepath.Base(file) == "README.md" {
			continue
		}
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		page, err := parse(strings.TrimSuffix(filepath.Base(file), ".md"), string(text), audience)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if audience == Everyone || page.isInApp {
			pages = append(pages, page)
		}
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("%s does not contain pages", directory)
	}
	slices.SortFunc(pages, func(one, other Page) int { return one.order - other.order })
	if audience == Everyone {
		err = checkLinks(pages)
	}
	return pages, err
}

// Encode returns the content of pages.json with one page per line.
func Encode(pages []Page) ([]byte, error) {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	separator := "[\n"
	for _, page := range pages {
		encoded.WriteString(separator)
		err := encoder.Encode(page)
		if err != nil {
			return nil, err
		}
		separator = ","
	}
	encoded.WriteString("]\n")
	return encoded.Bytes(), nil
}

func parse(name string, text string, audience Audience) (Page, error) {
	page := Page{Name: name}
	rest, hasHeader := strings.CutPrefix(text, "---\n")
	header, body, isClosed := strings.Cut(rest, "\n---\n")
	if !hasHeader || !isClosed {
		return page, fmt.Errorf("the page must begin with title, summary, section and order between two lines of ---")
	}
	for line := range strings.Lines(header) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
		var err error
		switch key {
		case "title":
			page.Title = value
		case "summary":
			page.Summary = value
		case "section":
			page.Section = value
		case "order":
			page.order, err = strconv.Atoi(value)
		case "app":
			page.isInApp = value == "yes"
		default:
			err = fmt.Errorf("unknown setting %q", key)
		}
		if err != nil {
			return page, err
		}
	}
	if page.Title == "" || page.Summary == "" || page.Section == "" || page.order == 0 {
		return page, fmt.Errorf("title, summary, section or order is missing")
	}
	body = part.ReplaceAllStringFunc(body, func(marked string) string {
		found := part.FindStringSubmatch(marked)
		audiences, isKnown := audiencesOfParts[found[1]]
		switch {
		case !isKnown:
			return marked
		case slices.Contains(audiences, audience):
			return found[2]
		}
		return ""
	})
	if strings.Contains(body, "<!--") {
		return page, fmt.Errorf("a marker is unknown or does not have an end: %q", firstLine(body[strings.Index(body, "<!--"):]))
	}
	var err error
	page.Blocks, err = parseBlocks(strings.Split(body, "\n"))
	return page, err
}

func parseBlocks(lines []string) ([]Block, error) {
	var blocks []Block
	for index := 0; index < len(lines); {
		line := lines[index]
		// take returns the current line and the following lines that meet the condition.
		take := func(belongs func(line string) bool) []string {
			start := index
			for index++; index < len(lines) && belongs(lines[index]); index++ {
			}
			return lines[start:index]
		}
		var block Block
		var err error
		switch {
		case strings.TrimSpace(line) == "":
			index++
			continue
		case strings.HasPrefix(line, "```"):
			code := take(func(line string) bool { return line != "```" })
			if index == len(lines) {
				return nil, fmt.Errorf("a block of code does not have an end: %q", line)
			}
			index++
			block = Block{Kind: Code, Code: strings.Join(code[1:], "\n")}
		case strings.HasPrefix(line, "#"):
			level := len(line) - len(strings.TrimLeft(line, "#"))
			if level != 2 && level != 3 {
				return nil, fmt.Errorf("headings must begin with ## or ###: %q", line)
			}
			index++
			block = Block{Kind: Heading, Level: level, ID: anchorOf(line)}
			block.Text, err = parseSpans(strings.TrimSpace(line[level:]))
		case strings.HasPrefix(line, "|"):
			block = Block{Kind: Table}
			block.Rows, err = parseTable(take(func(line string) bool { return strings.HasPrefix(line, "|") }))
		case strings.HasPrefix(line, "> "):
			quote := take(func(line string) bool { return strings.HasPrefix(line, "> ") })
			block = Block{Kind: Quote}
			block.Text, err = parseSpans(strings.ReplaceAll(strings.Join(quote, " ")[2:], " > ", " "))
		case isItem(line):
			block = Block{Kind: List, IsOrdered: !strings.HasPrefix(line, "- ")}
			block.Items, err = parseItems(take(func(line string) bool { return isItem(line) || strings.HasPrefix(line, "  ") }))
		default:
			block = Block{Kind: Paragraph}
			block.Text, err = parseSpans(strings.Join(take(func(line string) bool {
				return line != "" && !isItem(line) && !strings.ContainsAny(line[:1], "|#>`") || strings.HasPrefix(line, "`") && !strings.HasPrefix(line, "```")
			}), " "))
		}
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block)
	}
	return blocks, nil
}

func isItem(line string) bool {
	return strings.HasPrefix(line, "- ") || numberedItem.MatchString(line)
}

func parseItems(lines []string) ([][]Span, error) {
	var texts []string
	for _, line := range lines {
		if isItem(line) {
			_, text, _ := strings.Cut(line, " ")
			texts = append(texts, text)
		} else {
			texts[len(texts)-1] += " " + strings.TrimSpace(line)
		}
	}
	return parseEach(texts)
}

func parseTable(lines []string) ([][][]Span, error) {
	if len(lines) < 3 || strings.Trim(lines[1], "|-: ") != "" {
		return nil, fmt.Errorf("the second line of a table must be |---|---|: %q", lines[0])
	}
	var rows [][][]Span
	for index, line := range lines {
		if index == 1 {
			continue
		}
		// An escaped vertical bar belongs to the text of a cell.
		row := strings.TrimSpace(strings.ReplaceAll(line, `\|`, "\x00"))
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(row, "|"), "|"), "|")
		for cell := range cells {
			cells[cell] = strings.ReplaceAll(strings.TrimSpace(cells[cell]), "\x00", "|")
		}
		if len(rows) > 0 && len(cells) != len(rows[0]) {
			return nil, fmt.Errorf("a row has %d cells, but the header has %d: %q", len(cells), len(rows[0]), line)
		}
		parsed, err := parseEach(cells)
		if err != nil {
			return nil, err
		}
		rows = append(rows, parsed)
	}
	return rows, nil
}

func parseEach(texts []string) ([][]Span, error) {
	var parsed [][]Span
	for _, text := range texts {
		spans, err := parseSpans(text)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, spans)
	}
	return parsed, nil
}

func parseSpans(text string) ([]Span, error) {
	spans := []Span{}
	end := 0
	addPlain := func(plain string) error {
		if character := forbidden.FindString(plain); character != "" {
			return fmt.Errorf("use words or plain punctuation instead of %q: %q", character, text)
		}
		if plain != "" {
			spans = append(spans, Span{Text: plain})
		}
		return nil
	}
	for _, match := range span.FindAllStringSubmatchIndex(text, -1) {
		err := addPlain(text[end:match[0]])
		if err != nil {
			return nil, err
		}
		end = match[1]
		group := func(number int) string {
			if match[2*number] < 0 {
				return ""
			}
			return text[match[2*number]:match[2*number+1]]
		}
		switch {
		case group(1) != "":
			spans = append(spans, Span{Text: group(1), IsCode: true})
		case group(2) != "":
			spans = append(spans, Span{Text: group(2), IsStrong: true})
		default:
			label, isCode := strings.CutPrefix(group(3), "`")
			link := Span{Text: strings.TrimSuffix(label, "`"), IsCode: isCode}
			target, anchor, _ := strings.Cut(group(4), "#")
			switch {
			case strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "/"):
				link.URL = group(4)
			case strings.HasSuffix(target, ".md") || target == "" && anchor != "":
				link.Page, link.Anchor = strings.TrimSuffix(target, ".md"), anchor
			default:
				return nil, fmt.Errorf("links must lead to https://, to a path of the website, to a page such as repairs.md or to a heading such as #license: %q", group(4))
			}
			spans = append(spans, link)
		}
	}
	err := addPlain(text[end:])
	return spans, err
}

// anchorOf returns the anchor that GitHub generates for a heading.
func anchorOf(line string) string {
	text := strings.ToLower(strings.TrimSpace(strings.TrimLeft(line, "#")))
	return strings.ReplaceAll(notInAnchor.ReplaceAllString(text, ""), " ", "-")
}

func checkLinks(pages []Page) error {
	anchors := map[string]map[string]bool{}
	for _, page := range pages {
		anchors[page.Name] = map[string]bool{"": true}
		for _, block := range page.Blocks {
			if block.Kind == Heading {
				if anchors[page.Name][block.ID] {
					return fmt.Errorf("%s.md has two headings with the anchor %q", page.Name, block.ID)
				}
				anchors[page.Name][block.ID] = true
			}
		}
	}
	for _, page := range pages {
		for span := range page.spans() {
			target := cmp.Or(span.Page, page.Name)
			if !anchors[target][span.Anchor] {
				return fmt.Errorf("%s.md links to %s.md#%s, which does not exist", page.Name, target, span.Anchor)
			}
		}
	}
	return nil
}

// spans iterates over all spans of the page.
func (page Page) spans() func(yield func(Span) bool) {
	return func(yield func(Span) bool) {
		for _, block := range page.Blocks {
			texts := append([][]Span{block.Text}, block.Items...)
			for _, row := range block.Rows {
				texts = append(texts, row...)
			}
			for _, text := range texts {
				for _, span := range text {
					if !yield(span) {
						return
					}
				}
			}
		}
	}
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
