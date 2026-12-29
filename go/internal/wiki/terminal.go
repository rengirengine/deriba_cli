package wiki

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"deriba/internal/textfmt"
)

// Text formats the page as plain text for a terminal of this width.
func (page Page) Text(width int) string {
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n%s\n", page.Title, strings.Repeat("=", utf8.RuneCountInString(page.Title)))
	for _, block := range page.Blocks {
		text.WriteString("\n")
		switch block.Kind {
		case Heading:
			title := plainText(block.Text, false)
			text.WriteString(title + "\n")
			if block.Level == 2 {
				text.WriteString(strings.Repeat("-", utf8.RuneCountInString(title)) + "\n")
			}
		case Paragraph:
			writeWrapped(&text, "", "", plainText(block.Text, false), width)
		case Quote:
			writeWrapped(&text, "  ", "  ", plainText(block.Text, false), width)
		case List:
			for index, item := range block.Items {
				mark := "- "
				if block.IsOrdered {
					mark = fmt.Sprintf("%d. ", index+1)
				}
				writeWrapped(&text, mark, strings.Repeat(" ", len(mark)), plainText(item, false), width)
			}
		case Code:
			for line := range strings.SplitSeq(block.Code, "\n") {
				text.WriteString(strings.TrimRight("    "+line, " ") + "\n")
			}
		case Table:
			writeTable(&text, block.Rows, width)
		}
	}
	return text.String()
}

// plainText adds the target after each link. It encloses code in backticks, except in tables, where the
// column already identifies commands.
func plainText(spans []Span, isInTable bool) string {
	var text strings.Builder
	for _, span := range spans {
		if span.IsCode && !isInTable {
			text.WriteString("`" + span.Text + "`")
		} else {
			text.WriteString(span.Text)
		}
		if span.Page != "" {
			fmt.Fprintf(&text, " (deriba help wiki %s)", span.Page)
		} else if strings.HasPrefix(span.URL, "https://") {
			fmt.Fprintf(&text, " (%s)", span.URL)
		}
	}
	return text.String()
}

func writeWrapped(text *strings.Builder, first string, next string, paragraph string, width int) {
	prefix := first
	for _, line := range textfmt.Wrap(paragraph, width-len(first)) {
		text.WriteString(prefix + line + "\n")
		prefix = next
	}
}

// writeTable aligns the columns. If the terminal is too narrow, it writes each row as a list item.
func writeTable(text *strings.Builder, rows [][][]Span, width int) {
	cells := make([][]string, len(rows))
	widths := make([]int, len(rows[0]))
	for index, row := range rows {
		for column, cell := range row {
			cells[index] = append(cells[index], plainText(cell, true))
			widths[column] = max(widths[column], utf8.RuneCountInString(cells[index][column]))
		}
	}
	last := len(widths) - 1
	indent := 0
	for _, column := range widths[:last] {
		indent += column + 2
	}
	const narrowestColumn = 30
	if width-indent < min(widths[last], narrowestColumn) {
		for _, row := range cells[1:] {
			writeWrapped(text, "- ", "  ", row[0], width)
			for column, cell := range row[1:] {
				if cell != "" {
					writeWrapped(text, "  ", "  ", cells[0][column+1]+": "+cell, width)
				}
			}
		}
		return
	}
	for _, row := range cells {
		var start strings.Builder
		for column, cell := range row[:last] {
			start.WriteString(cell + strings.Repeat(" ", widths[column]+2-utf8.RuneCountInString(cell)))
		}
		prefix := start.String()
		lines := textfmt.Wrap(row[last], width-indent)
		if len(lines) == 0 {
			lines = []string{""}
		}
		for _, line := range lines {
			text.WriteString(strings.TrimRight(prefix+line, " ") + "\n")
			prefix = strings.Repeat(" ", indent)
		}
	}
}
