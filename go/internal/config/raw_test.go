package config

// These helpers of FuzzRawGrammarRoundTrip (language_test.go) write a raw tree as configuration text and
// compare two trees.

import (
	"fmt"
	"slices"
	"strings"
)

func (configuration *rawConfiguration) format() string {
	var text strings.Builder
	for _, section := range configuration.sections {
		formatNode(&text, section, 0)
	}
	return text.String()
}

// formatNode writes a node and its descendants. The depth is 0 for *** sections ***, 1 for +, 2 for ++.
func formatNode(text *strings.Builder, node *rawNode, depth int) {
	if depth == 0 {
		fmt.Fprintf(text, "*** %s ***\n", node.name)
	} else {
		fmt.Fprintf(text, "%s %s\n", strings.Repeat("+", depth), node.name)
	}
	// In a continuation line, # does not begin a comment. Values and rows that contain # are therefore written
	// on a continuation line.
	for _, variable := range node.variables {
		if strings.Contains(variable.value, "#") {
			fmt.Fprintf(text, "%s = \\\n%s\n", variable.name, variable.value)
			continue
		}
		fmt.Fprintf(text, "%s = %s\n", variable.name, variable.value)
	}
	for _, row := range node.rows {
		var quotedCells []string
		for _, cell := range row.cells {
			quotedCells = append(quotedCells, quoteCell(cell))
		}
		line := strings.Join(quotedCells, " ")
		if strings.Contains(line, "#") {
			text.WriteString("\\\n")
		}
		text.WriteString(line + "\n")
	}
	for _, child := range node.children {
		formatNode(text, child, depth+1)
	}
}

// quoteCell quotes a cell if splitTableCells would otherwise read it differently. This includes cells with
// other whitespace at either end, such as form feeds, because the parser trims each line.
func quoteCell(cell string) string {
	if cell != "" && cell == strings.TrimSpace(cell) && !strings.ContainsAny(cell, " \t\"'\\=") && !strings.ContainsAny(cell[:1], "@+*") {
		return cell
	}
	escaper := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + escaper.Replace(cell) + `"`
}

func (configuration *rawConfiguration) equalIgnoringPositions(other *rawConfiguration) bool {
	if len(configuration.sections) != len(other.sections) {
		return false
	}
	for index := range configuration.sections {
		if !nodesEqualIgnoringPositions(configuration.sections[index], other.sections[index]) {
			return false
		}
	}
	return true
}

func nodesEqualIgnoringPositions(node *rawNode, otherNode *rawNode) bool {
	isSameShape := node.name == otherNode.name &&
		len(node.variables) == len(otherNode.variables) &&
		len(node.rows) == len(otherNode.rows) &&
		len(node.children) == len(otherNode.children)
	if !isSameShape {
		return false
	}
	for index := range node.variables {
		variable := node.variables[index]
		otherVariable := otherNode.variables[index]
		if variable.name != otherVariable.name || variable.value != otherVariable.value {
			return false
		}
	}
	for index := range node.rows {
		if !slices.Equal(node.rows[index].cells, otherNode.rows[index].cells) {
			return false
		}
	}
	for index := range node.children {
		if !nodesEqualIgnoringPositions(node.children[index], otherNode.children[index]) {
			return false
		}
	}
	return true
}
