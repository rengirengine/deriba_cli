package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deriba/internal/diagnosis"
)

// Programs use the cause in the JSON documents, so wiki/json.md must describe all causes.
func TestEachCauseIsDocumented(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "wiki", "json.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, afterHeading, _ := strings.Cut(string(content), "| `cause` | `location` | Meaning |")
	table, _, _ := strings.Cut(afterHeading, "\n\n")
	for _, cause := range diagnosis.Causes {
		if !strings.Contains(table, "`"+string(cause)+"`") {
			t.Errorf("wiki/json.md does not explain the cause %s", cause)
		}
	}
}
