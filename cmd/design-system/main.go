// Command design-system writes the console's design system as the files of a Design System artifact.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/justmike1/arbetern/internal/designsystem"
)

func main() {
	root := flag.String("root", ".", "the checkout to read")
	by := flag.String("by", "", "who makes this change, for the artifact's index (default: the git user)")
	via := flag.String("via", "cmd/design-system", "where the change is made from, for the artifact's index")
	note := flag.String("note", "", "one line about the change, for the artifact's index")
	index := flag.String("index", "", "the artifact's current design-system.json, when it has one, so that what the page wrote into it is kept")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/design-system [flags] <new folder>")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if *by == "" {
		*by = git(*root, "config", "user.name")
	}
	commit := git(*root, "rev-parse", "--short", "HEAD")
	if commit != "" && git(*root, "status", "--porcelain") != "" {
		commit += " with uncommitted changes"
	}
	report, err := designsystem.Build(designsystem.Options{
		Root: *root, Out: flag.Arg(0), By: *by, Via: *via, Note: *note, Commit: commit, Index: *index, Now: time.Now(),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "design-system:", err)
		os.Exit(1)
	}
	fmt.Printf("%d files in %s: %d components, %d themes.\n", len(report.Files), report.Dir, len(report.Components), len(report.Themes))
	for _, short := range report.Shortfalls {
		fmt.Println("Contrast:", short)
	}
}

func git(dir string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
