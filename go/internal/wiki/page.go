// Package wiki contains the help pages. `make wiki` generates pages.json from the Markdown files in the
// directory wiki. It also writes copies to the repositories of the website and of the Mac app.
package wiki

import (
	_ "embed"
	"encoding/json"
	"sync"
)

type Page struct {
	// Name is the file name without its extension.
	Name    string  `json:"name"`
	Title   string  `json:"title"`
	Summary string  `json:"summary"`
	Section string  `json:"section"`
	Blocks  []Block `json:"blocks"`
	order   int
	isInApp bool
}

type Kind string

const (
	Heading   Kind = "heading"
	Paragraph Kind = "paragraph"
	List      Kind = "list"
	Table     Kind = "table"
	Code      Kind = "code"
	Quote     Kind = "quote"
)

// Block is a part of a page. Kind determines which of the other fields are set.
type Block struct {
	Kind Kind `json:"kind"`
	// Level is 2 or 3, and ID is the anchor of the heading.
	Level int    `json:"level,omitempty"`
	ID    string `json:"id,omitempty"`
	// Text is set for headings, paragraphs and quotations.
	Text      []Span   `json:"text,omitempty"`
	Items     [][]Span `json:"items,omitempty"`
	IsOrdered bool     `json:"is_ordered,omitempty"`
	// Rows contains the cells of a table. The first row is the header.
	Rows [][][]Span `json:"rows,omitempty"`
	Code string     `json:"code,omitempty"`
}

// Span is a piece of text with a single style or link.
type Span struct {
	Text     string `json:"text"`
	IsCode   bool   `json:"is_code,omitempty"`
	IsStrong bool   `json:"is_strong,omitempty"`
	// Page and Anchor link to a page of the wiki, and URL links to a website. If Page is empty, Anchor refers to
	// the same page.
	Page   string `json:"page,omitempty"`
	Anchor string `json:"anchor,omitempty"`
	URL    string `json:"url,omitempty"`
}

//go:embed pages.json
var encodedPages []byte

// Pages returns the pages in the order that their headers define.
var Pages = sync.OnceValue(func() []Page {
	var pages []Page
	err := json.Unmarshal(encodedPages, &pages)
	if err != nil {
		panic("pages.json is damaged: " + err.Error())
	}
	return pages
})

// Find returns the page with this name or nil.
func Find(name string) *Page {
	for _, page := range Pages() {
		if page.Name == name {
			return &page
		}
	}
	return nil
}
