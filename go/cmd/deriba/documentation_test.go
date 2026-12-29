package main

// This file compares the documentation with the commands and their JSON documents.

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Earlier versions measured in rounds with pauses between them. Now, Deriba measures continuously, so this
// word must no longer appear in texts.
func TestNoTextSpeaksOfRounds(t *testing.T) {
	repository := filepath.Join("..", "..", "..")
	// The verb, as in "rounds a number", is allowed.
	earlierWord := regexp.MustCompile(`(?i)\b(a|an|the|this|one|each|every|per|first|next|last|latest|between|measurement) rounds?\b[^(]\s*\w*|\brounds? (of|begins?|ends?|lasts?)\b`)
	fileCount := 0
	for _, directory := range []string{"wiki", "go", "csharp/src", "csharp/tests", "contrib", "README.md"} {
		err := filepath.WalkDir(filepath.Join(repository, directory), func(path string, entry fs.DirEntry, err error) error {
			hasText := slices.Contains([]string{".md", ".go", ".cs", ".swift"}, filepath.Ext(path))
			if err != nil || entry.IsDir() || !hasText || filepath.Base(path) == "documentation_test.go" {
				return err
			}
			fileCount++
			text, err := os.ReadFile(path)
			for _, found := range earlierWord.FindAllString(string(text), -1) {
				if !strings.Contains(found, "trip") {
					t.Errorf("%s contains %q", path, found)
				}
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if fileCount < 100 {
		t.Errorf("the test read %d files", fileCount)
	}
}

// readDocumentedExamples returns the JSON examples below a heading of a file in wiki/.
func readDocumentedExamples(t *testing.T, fileName string, heading string) []string {
	t.Helper()
	documentation, err := os.ReadFile(filepath.Join("..", "..", "..", "wiki", fileName))
	if err != nil {
		t.Fatal(err)
	}
	_, section, isFound := strings.Cut(string(documentation), "# "+heading+"\n")
	if !isFound {
		t.Fatalf("wiki/%s does not have the section %q", fileName, heading)
	}
	section = regexp.MustCompile(`(?s)\n#.*`).ReplaceAllString(section, "")
	var examples []string
	for _, match := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(section, -1) {
		examples = append(examples, match[1])
	}
	return examples
}

// requireDocumentedForm checks that the document has the same fields as an example in wiki/. The example is
// identified by its file, its heading and its index below this heading. The values can differ. An object can
// be null, and a list can be empty, in either of the two.
func requireDocumentedForm(t *testing.T, document string, fileName string, heading string, exampleIndex int) {
	t.Helper()
	examples := readDocumentedExamples(t, fileName, heading)
	if exampleIndex >= len(examples) {
		t.Fatalf("the section %q of wiki/%s has %d examples", heading, fileName, len(examples))
	}
	var printed, documented any
	err := json.Unmarshal([]byte(document), &printed)
	if err != nil {
		t.Fatalf("%v:\n%s", err, document)
	}
	err = json.Unmarshal([]byte(examples[exampleIndex]), &documented)
	if err != nil {
		t.Fatalf("the example %d of the section %q is not JSON: %v", exampleIndex, heading, err)
	}
	compareForms(t, "the document", printed, documented)
}

// compareForms compares the fields of two JSON values. place is the path of the value for the messages.
func compareForms(t *testing.T, place string, printed any, documented any) {
	t.Helper()
	switch documented := documented.(type) {
	case nil:
		return
	case map[string]any:
		if printed == nil {
			return
		}
		fields, isObject := printed.(map[string]any)
		if !isObject {
			t.Errorf("%s is %v, but the documentation shows an object", place, printed)
			return
		}
		for name, value := range documented {
			field, isPrinted := fields[name]
			if !isPrinted {
				t.Errorf("%s does not have the documented field %s", place, name)
				continue
			}
			compareForms(t, place+"."+name, field, value)
		}
		for name := range fields {
			if _, isDocumented := documented[name]; !isDocumented {
				t.Errorf("%s has the field %s, which the documentation does not show", place, name)
			}
		}
	case []any:
		elements, isList := printed.([]any)
		if !isList {
			t.Errorf("%s is %v, but the documentation shows a list", place, printed)
			return
		}
		if len(documented) == 0 {
			return
		}
		for _, element := range elements {
			compareForms(t, place+"[]", element, documented[0])
		}
	default:
		if printed != nil && jsonTypeOf(printed) != jsonTypeOf(documented) {
			t.Errorf("%s is %v, but the documentation shows %v", place, printed, documented)
		}
	}
}

// jsonTypeOf returns the name of the JSON type. The value must not be nil.
func jsonTypeOf(value any) string {
	switch value.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case []any:
		return "list"
	}
	return "object"
}

func TestTheDocumentationUsesExistingCommandsAndOptions(t *testing.T) {
	documents, err := filepath.Glob(filepath.Join("..", "..", "..", "wiki", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	documents = append(documents, filepath.Join("..", "..", "..", "README.md"))
	commandLineCount := 0
	for _, path := range documents {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, commandLine := range commandLinesInMarkdown(string(text)) {
			commandLineCount++
			problem := problemOfDocumentedCommand(commandLine)
			if problem != "" {
				t.Errorf("%s: deriba %s: %s", filepath.Base(path), commandLine, problem)
			}
		}
	}
	if commandLineCount < 100 {
		t.Errorf("the test found only %d command lines in the documentation", commandLineCount)
	}
}

// commandLinesInMarkdown returns the arguments of all `deriba` commands in the code blocks and the inline
// code of a document.
func commandLinesInMarkdown(text string) []string {
	var commandLines []string
	parts := strings.Split(text, "```")
	for index, part := range parts {
		pattern := regexp.MustCompile("`deriba ([^`]+)`")
		if index%2 == 1 {
			pattern = regexp.MustCompile(`(?m)^(?:\$ )?deriba ([^\n]+)`)
		}
		for _, match := range pattern.FindAllStringSubmatch(part, -1) {
			commandLines = append(commandLines, match[1])
		}
	}
	return commandLines
}

// problemOfDocumentedCommand returns why a documented command line is not valid, or an empty string.
func problemOfDocumentedCommand(commandLine string) string {
	words := strings.Fields(commandLine)
	if commandLine == "--json" {
		return ""
	}
	documented, isFound := findCommand(allCommands(), words[0])
	if !isFound {
		return "the command does not exist"
	}
	usage := documented.usage
	if len(words) > 1 {
		subcommand, isSubcommand := findCommand(documented.subcommands, words[1])
		if isSubcommand {
			usage = subcommand.usage
		}
	}
	options := usageOptions(usage)
	for _, word := range words {
		name, isOption := strings.CutPrefix(strings.Trim(word, "[]"), "--")
		name, _, _ = strings.Cut(name, "=")
		if !isOption || name == "help" {
			continue
		}
		hasName := func(option usageOption) bool { return option.name == name }
		if !slices.ContainsFunc(options, hasName) {
			return "the option --" + name + " does not exist"
		}
	}
	return ""
}
