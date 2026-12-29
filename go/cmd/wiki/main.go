// The wiki command validates the Markdown files of the wiki and writes them as JSON for the command line, the
// website and the Mac app (see wiki/README.md).
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"

	"deriba/internal/wiki"
)

func main() {
	directory := flag.String("from", "../wiki", "the directory with the Markdown files")
	forApp := flag.Bool("app", false, "write the pages for the Mac app from the website")
	forAppStore := flag.Bool("app-store", false, "write the pages for the Mac app from the App Store")
	isCheck := flag.Bool("check", false, "compare the file with the pages without writing it")
	flag.Parse()
	audience := wiki.Everyone
	if *forApp {
		audience = wiki.AppUsers
	}
	if *forAppStore {
		audience = wiki.AppStoreUsers
	}
	err := run(*directory, audience, *isCheck, flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "wiki:", err)
		os.Exit(1)
	}
}

func run(directory string, audience wiki.Audience, isCheck bool, file string) error {
	pages, err := wiki.Read(directory, audience)
	if err != nil {
		return err
	}
	encoded, err := wiki.Encode(pages)
	if err != nil {
		return err
	}
	present, err := os.ReadFile(file)
	if err == nil && bytes.Equal(present, encoded) {
		return nil
	}
	if isCheck {
		return fmt.Errorf("%s is outdated. Run `make wiki` in deriba_cli", file)
	}
	return os.WriteFile(file, encoded, 0o644)
}
