// Package guides holds arbetern's own documentation, by topic and section, for the sessions that are asked about arbetern.
package guides

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	maxWholeGuide = 6000
	maxSection    = 12000
	maxSummary    = 240
	maxSnippet    = 200
	defaultFinds  = 8
)

var (
	headingRe = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	fenceRe   = regexp.MustCompile("^\\s*(```|~~~)")
	linkRe    = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	quoteRe   = regexp.MustCompile(`(?m)^>\s?`)
	proseRe   = regexp.MustCompile(`^[\pL\pN"'(*_]`)
)

// Guide is one document: its sections in reading order, the first of them the text under its title.
type Guide struct {
	Topic    string
	Title    string
	Summary  string
	Sections []Section
	size     int
}

// Section is one heading of a guide and the text under it, up to the next heading of any level.
type Section struct {
	Title string
	Level int
	Body  string
}

// Library is every guide, by topic.
type Library struct {
	guides []Guide
}

// Hit is a section a search found.
type Hit struct {
	Topic   string
	Section string
	Snippet string
}

// Load reads the Markdown files of fsys that match a pattern; a file's topic is its name in lower case, without the extension.
func Load(fsys fs.FS, patterns ...string) (*Library, error) {
	var files []string
	for _, pattern := range patterns {
		found, err := fs.Glob(fsys, pattern)
		if err != nil {
			return nil, fmt.Errorf("guides: %s: %w", pattern, err)
		}
		files = append(files, found...)
	}
	slices.Sort(files)
	l := &Library{}
	for _, file := range slices.Compact(files) {
		raw, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("guides: %w", err)
		}
		g := parse(topicOf(file), string(raw))
		if len(g.Sections) == 0 {
			return nil, fmt.Errorf("guides: %s is empty", file)
		}
		if g.Title == "" {
			g.Title = strings.ToUpper(g.Topic[:1]) + g.Topic[1:]
		}
		l.guides = append(l.guides, g)
	}
	slices.SortFunc(l.guides, func(a, b Guide) int { return strings.Compare(a.Topic, b.Topic) })
	for i := 1; i < len(l.guides); i++ {
		if l.guides[i].Topic == l.guides[i-1].Topic {
			return nil, fmt.Errorf("guides: two files are named %s", l.guides[i].Topic)
		}
	}
	return l, nil
}

func topicOf(file string) string {
	name := strings.TrimSuffix(path.Base(file), path.Ext(file))
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}

func parse(topic, raw string) Guide {
	g := Guide{Topic: topic, size: len(raw)}
	cur := Section{}
	fenced := false
	var body []string
	flush := func() {
		cur.Body = strings.TrimSpace(strings.Join(body, "\n"))
		if cur.Title != "" || cur.Body != "" {
			g.Sections = append(g.Sections, cur)
		}
		body = body[:0]
	}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if fenceRe.MatchString(line) {
			fenced = !fenced
		}
		m := headingRe.FindStringSubmatch(line)
		if fenced || m == nil {
			body = append(body, line)
			continue
		}
		level, title := len(m[1]), plain(m[2])
		if level == 1 && g.Title == "" {
			g.Title = title
			body = body[:0]
			continue
		}
		flush()
		cur = Section{Title: title, Level: level}
	}
	flush()
	for _, s := range g.Sections[:min(len(g.Sections), 2)] {
		if g.Summary = summary(s.Body); g.Summary != "" {
			break
		}
	}
	return g
}

func plain(s string) string {
	s = linkRe.ReplaceAllString(s, "$1")
	return strings.TrimSpace(strings.NewReplacer("`", "", "**", "").Replace(s))
}

func summary(body string) string {
	for _, para := range strings.Split(body, "\n\n") {
		para = strings.TrimSpace(quoteRe.ReplaceAllString(para, ""))
		if !proseRe.MatchString(para) {
			continue
		}
		return clip(strings.Join(strings.Fields(plain(para)), " "), maxSummary)
	}
	return ""
}

func clip(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:limit])) + "…"
}

// Topics lists the topics in order.
func (l *Library) Topics() []string {
	out := make([]string, len(l.guides))
	for i, g := range l.guides {
		out[i] = g.Topic
	}
	return out
}

// Index is one line a guide: its topic, its title and what it covers.
func (l *Library) Index() string {
	var b strings.Builder
	for _, g := range l.guides {
		fmt.Fprintf(&b, "- %s: %s", g.Topic, g.Title)
		if g.Summary != "" {
			b.WriteString(". " + g.Summary)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func (l *Library) guide(topic string) (Guide, bool) {
	topic = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(topic, ".md")))
	topic = strings.ReplaceAll(strings.ReplaceAll(topic, "_", "-"), " ", "-")
	i := slices.IndexFunc(l.guides, func(g Guide) bool { return g.Topic == topic })
	if i < 0 {
		return Guide{}, false
	}
	return l.guides[i], true
}

// Read returns a guide: whole when it is short, otherwise its opening text and the headings to read it by.
func (l *Library) Read(topic string) (string, bool) {
	g, ok := l.guide(topic)
	if !ok {
		return "", false
	}
	var b strings.Builder
	b.WriteString("# " + g.Title + "\n")
	if g.size <= maxWholeGuide {
		for _, s := range g.Sections {
			b.WriteString("\n" + s.text() + "\n")
		}
		return strings.TrimSpace(b.String()), true
	}
	if len(g.Sections) > 0 && g.Sections[0].Title == "" {
		b.WriteString("\n" + g.Sections[0].Body + "\n")
	}
	b.WriteString("\nSections of this guide, each read by its heading:\n")
	for i, s := range g.Sections {
		if s.Title == "" {
			continue
		}
		fmt.Fprintf(&b, "%s- %s (%d characters)\n", strings.Repeat("  ", max(s.Level-2, 0)), s.Title, g.span(i))
	}
	return strings.TrimSpace(b.String()), true
}

func (s Section) text() string {
	if s.Title == "" {
		return s.Body
	}
	return strings.TrimSpace(strings.Repeat("#", s.Level) + " " + s.Title + "\n\n" + s.Body)
}

func (g Guide) nextSibling(i int) int {
	for j := i + 1; j < len(g.Sections); j++ {
		if g.Sections[j].Level <= g.Sections[i].Level {
			return j
		}
	}
	return len(g.Sections)
}

func (g Guide) span(i int) int {
	n := 0
	for _, s := range g.Sections[i:g.nextSibling(i)] {
		n += len(s.text())
	}
	return n
}

// Section returns the text under one heading of a guide, the headings under it included; a part of the heading is enough when only one has it.
func (l *Library) Section(topic, heading string) (string, bool) {
	g, ok := l.guide(topic)
	if !ok {
		return "", false
	}
	i := g.find(heading)
	if i < 0 {
		return "", false
	}
	var b strings.Builder
	for j, s := range g.Sections[i:g.nextSibling(i)] {
		if b.Len()+len(s.text()) > maxSection && j > 0 {
			b.WriteString("\n\nThe rest of this section is read by its own headings:\n")
			for _, rest := range g.Sections[i+j : g.nextSibling(i)] {
				b.WriteString("- " + rest.Title + "\n")
			}
			break
		}
		b.WriteString("\n\n" + s.text())
	}
	return clip(strings.TrimSpace(b.String()), maxSection), true
}

func (g Guide) find(heading string) int {
	want := strings.ToLower(strings.TrimSpace(strings.TrimLeft(heading, "# ")))
	if want == "" {
		return -1
	}
	partial := -1
	for i, s := range g.Sections {
		have := strings.ToLower(s.Title)
		switch {
		case have == want:
			return i
		case !strings.Contains(have, want):
		case partial == -1:
			partial = i
		default:
			partial = -2
		}
	}
	return max(partial, -1)
}

// Find returns the sections that hold every word of query, those that name it in their heading first.
func (l *Library) Find(query string) []Hit {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil
	}
	var titled, other []Hit
	for _, g := range l.guides {
		for _, s := range g.Sections {
			heading, body := strings.ToLower(g.Title+" "+s.Title), strings.ToLower(s.Body)
			if !holds(heading+"\n"+body, words) {
				continue
			}
			hit := Hit{Topic: g.Topic, Section: s.Title, Snippet: snippet(s.Body, body, words[0])}
			if holds(heading, words) {
				titled = append(titled, hit)
			} else {
				other = append(other, hit)
			}
		}
	}
	hits := append(titled, other...)
	return hits[:min(len(hits), defaultFinds)]
}

func holds(text string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

func snippet(body, lower, word string) string {
	at := min(max(strings.Index(lower, word), 0), len(body))
	start := max(strings.LastIndexAny(body[:at], ".\n")+1, at-maxSnippet/2, 0)
	if start > 0 && body[start-1] != ' ' && body[start-1] != '\n' {
		if next := strings.IndexAny(body[start:at], " \n"); next >= 0 {
			start += next + 1
		}
	}
	for start < at && !utf8.RuneStart(body[start]) {
		start++
	}
	return clip(strings.Join(strings.Fields(body[start:]), " "), maxSnippet)
}
