package main

import (
	"fmt"
	"strings"

	"deriba/internal/suggest"
	"deriba/internal/wiki"
)

// widestPage is the maximum line length, even in wider terminals.
const widestPage = 100

func printWiki(invocation *invocation, names []string) int {
	switch len(names) {
	case 0:
		section := ""
		for _, page := range wiki.Pages() {
			if page.Section != section {
				section = page.Section
				fmt.Fprintf(invocation.stdout, "%s:\n", section)
			}
			fmt.Fprintf(invocation.stdout, "  %-16s %s\n", page.Name, page.Summary)
		}
		fmt.Fprint(invocation.stdout, "\nRun `deriba help wiki PAGE` to read one of these pages.\n")
		return exitSuccess
	case 1:
		page := wiki.Find(names[0])
		if page == nil {
			var pages []string
			for _, page := range wiki.Pages() {
				pages = append(pages, page.Name)
			}
			fmt.Fprintf(invocation.stderr, "deriba: the wiki does not contain the page %q%s. Run `deriba help wiki` to list all pages\n", names[0], suggest.DidYouMean(names[0], pages))
			return exitUsage
		}
		fmt.Fprint(invocation.stdout, page.Text(widestPage))
		return exitSuccess
	}
	fmt.Fprintf(invocation.stderr, "deriba: help wiki accepts only one PAGE, but you entered %q\n", strings.Join(names, " "))
	return exitUsage
}
