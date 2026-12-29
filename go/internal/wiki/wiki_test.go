package wiki

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pagesDirectory = "../../../wiki"

const header = "---\ntitle: Example\nsummary: A page.\nsection: Start\norder: 1\napp: yes\n---\n"

// TestAllCopiesAreCurrent skips the copies in other repositories if these are not next to this one.
func TestAllCopiesAreCurrent(t *testing.T) {
	const website = "../../../../deriba_cloud/web/src/wiki/"
	const app = "../../../../deriba_macos/Sources/Deriba/Help/"
	copies := map[string]Audience{
		"pages.json":                     Everyone,
		website + "pages.json":           Everyone,
		app + "HelpPages.json":           AppUsers,
		app + "HelpPagesOfAppStore.json": AppStoreUsers,
	}
	for path, audience := range copies {
		present, err := os.ReadFile(path)
		if os.IsNotExist(err) && path != "pages.json" {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		pages, err := Read(pagesDirectory, audience)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := Encode(pages)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(present, encoded) {
			t.Errorf("%s is outdated: run `make wiki`", path)
		}
	}
}

func TestAPageForEachAudience(t *testing.T) {
	const text = header + `
Open the app<!-- command line -->, or run ` + "`deriba`" + `<!-- end -->.
<!-- command line -->

## Options

| Name | Meaning |
|---|---|
| ` + "`a\\|b`" + ` | **one** or [two](#options) |
| c | |
<!-- end -->
<!-- not app store -->
The full version costs $19.99.
<!-- end -->
<!-- app store -->
1. Click the icon.
2. Read the text
   that appears.
<!-- end -->
`
	page, err := parse("example", text, Everyone)
	if err != nil {
		t.Fatal(err)
	}
	const want = `Example
=======

Open the app, or run ` + "`deriba`" + `.

Options
-------

Name  Meaning
a|b   one or two
c

The full version costs $19.99.
`
	if got := page.Text(80); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	for audience, want := range map[Audience]string{
		AppUsers:      "\nOpen the app.\n\nThe full version costs $19.99.\n",
		AppStoreUsers: "\nOpen the app.\n\n1. Click the icon.\n2. Read the text that appears.\n",
	} {
		page, err = parse("example", text, audience)
		if err != nil {
			t.Fatal(err)
		}
		if got := page.Text(80); !strings.HasSuffix(got, want) {
			t.Errorf("got\n%s\nwant it to end with\n%s", got, want)
		}
	}
}

func TestANarrowTableBecomesAList(t *testing.T) {
	page, err := parse("example", header+"\n| Name | Meaning |\n|---|---|\n| first entry | a long description of the first entry |\n", Everyone)
	if err != nil {
		t.Fatal(err)
	}
	if got := page.Text(36); !strings.HasSuffix(got, "\n- first entry\n  Meaning: a long description of the\n  first entry\n") {
		t.Errorf("got\n%s", got)
	}
}

func TestMistakesOnAPage(t *testing.T) {
	for text, want := range map[string]string{
		"no header":                               "must begin with",
		"---\ntitle: Example\n---\n":              "is missing",
		header + "# Title\n":                      "must begin with ## or ###",
		header + "```\ncode\n":                    "does not have an end",
		header + "<!-- comand line -->\n":         "marker is unknown",
		header + "| a | b |\n|---|---|\n| c |\n":  "1 cells",
		header + "Settings → General\n":           "use words",
		header + "[Help](help.html)\n":            "links must lead",
		header + "[Help](missing.md)\n":           "does not exist",
		header + "[Help](#missing)\n":             "does not exist",
		header + "## Setup\n\ntext\n\n## Setup\n": "two headings",
	} {
		directory := t.TempDir()
		err := os.WriteFile(filepath.Join(directory, "example.md"), []byte(text), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Read(directory, Everyone)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q leads to the error %v, want %q", text, err, want)
		}
	}
}
