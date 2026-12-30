// Package instructions holds the rules every session gets, whatever the request.
package instructions

import (
	"embed"
	"fmt"
	"strings"
	"sync"

	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/text"
)

//go:embed blocks/*.md
var files embed.FS

//go:embed browser.md
var browserText string

//go:embed downloads.md
var downloadsText string

//go:embed containers.md
var containersText string

//go:embed attachments.md
var attachmentsText string

const (
	blocksDir    = "blocks"
	outputPrefix = "output_"
)

// Block is one titled section of the instructions.
type Block struct {
	ID    string
	Title string
	Body  string
}

var all = sync.OnceValue(func() []Block {
	entries, err := files.ReadDir(blocksDir)
	if err != nil {
		panic(fmt.Sprintf("instructions: read %s: %v", blocksDir, err))
	}
	out := make([]Block, 0, len(entries))
	for _, e := range entries {
		raw, err := files.ReadFile(blocksDir + "/" + e.Name())
		if err != nil {
			panic(fmt.Sprintf("instructions: read %s: %v", e.Name(), err))
		}
		b, err := parse(e.Name(), string(raw))
		if err != nil {
			panic(fmt.Sprintf("instructions: %s: %v", e.Name(), err))
		}
		out = append(out, b)
	}
	return out
})

func parse(name, raw string) (Block, error) {
	stem := strings.TrimSuffix(name, ".md")
	if len(stem) < 4 || stem[2] != '-' || !isDigit(stem[0]) || !isDigit(stem[1]) {
		return Block{}, fmt.Errorf("file name must be NN-<id>.md")
	}
	heading, body, _ := strings.Cut(strings.TrimSpace(raw), "\n")
	title, ok := strings.CutPrefix(heading, "# ")
	title, body = strings.TrimSpace(title), strings.TrimSpace(body)
	if !ok || title == "" {
		return Block{}, fmt.Errorf("first line must be a level-one heading")
	}
	if body == "" {
		return Block{}, fmt.Errorf("empty body")
	}
	return Block{ID: strings.ReplaceAll(stem[3:], "-", "_"), Title: title, Body: body}, nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (b Block) render() string { return "# " + b.Title + "\n\n" + b.Body }

// Blocks returns the always-on blocks in order, without the output rules.
func Blocks() []Block {
	var out []Block
	for _, b := range all() {
		if !strings.HasPrefix(b.ID, outputPrefix) {
			out = append(out, b)
		}
	}
	return out
}

// Output returns the formatting rules for the place the answer goes.
func Output(dest origin.Source) string {
	id := outputPrefix + string(outputFor(dest))
	for _, b := range all() {
		if b.ID == id {
			return b.render()
		}
	}
	panic("instructions: no output rules for " + id)
}

func outputFor(dest origin.Source) origin.Source {
	switch dest {
	case origin.Chat, origin.Workflow, origin.Dashboard:
		return dest
	case origin.Project:
		return origin.Workflow
	default:
		return origin.Slack
	}
}

// Browser returns the section a session with a browser gets: the hosts it reaches and, with an origin, where it starts signed in.
func Browser(hosts []string, origin string) string {
	signIn := "It starts signed out: no account is set up for it."
	if origin != "" {
		signIn = "It starts signed in to " + origin + " as a test account. When a page there shows the sign-in screen, the sign-in has run out: " +
			"close the browser with `playwright_browser_close` and open the page again, since arbetern renews the sign-in at the start of each request and before it runs out."
	}
	return text.FillPlaceholders(strings.TrimSpace(browserText), map[string]string{"hosts": strings.Join(hosts, ", "), "sign_in": signIn})
}

// Downloads returns the section a session that may download gets: the hosts it reads from.
func Downloads(hosts []string) string {
	return text.FillPlaceholders(strings.TrimSpace(downloadsText), map[string]string{"hosts": strings.Join(hosts, ", ")})
}

// Containers returns the section a session with a container engine gets.
func Containers() string { return strings.TrimSpace(containersText) }

// Attachments returns the section for a session that may hand files over.
func Attachments(maxBytes int64, maxFiles, days int) string {
	kept := fmt.Sprintf("%d days", days)
	if days == 1 {
		kept = "one day"
	}
	return text.FillPlaceholders(strings.TrimSpace(attachmentsText), map[string]string{
		"kept": kept, "max_size": text.Bytes(maxBytes), "max_files": fmt.Sprint(maxFiles),
	})
}

// Text returns every block joined by blank lines, with the output rules for dest last.
func Text(dest origin.Source) string {
	blocks := Blocks()
	parts := make([]string, 0, len(blocks)+1)
	for _, b := range blocks {
		parts = append(parts, b.render())
	}
	return strings.Join(append(parts, Output(dest)), "\n\n")
}
