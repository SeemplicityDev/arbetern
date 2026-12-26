package designsystem

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
)

type guide string

var (
	voidTags = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true}
	anyTag   = regexp.MustCompile(`<[^>]*>`)
	heading  = regexp.MustCompile(`(?s)<h[1-6][^>]*>(.*?)</h[1-6]>`)
	headNote = regexp.MustCompile(`(?s)<span class="dim small">(.*)</span>`)
	tokenRow = regexp.MustCompile(`(?s)<tr data-token="([a-z0-9-]+)"([^>]*)>.*?<td>(.*?)</td>`)
	rowAttr  = regexp.MustCompile(`data-(on|need)="([^"]*)"`)
	listItem = regexp.MustCompile(`(?s)<li>(.*?)</li>`)
	themeOf  = regexp.MustCompile(`data-theme="([a-z0-9-]+)"`)
	paraText = regexp.MustCompile(`(?s)<p(?:\s[^>]*)?>(.*?)</p>`)
)

func (g guide) element(attr, value string) (string, error) {
	needle := attr + `="` + value + `"`
	at := strings.Index(string(g), needle)
	if at < 0 {
		return "", fmt.Errorf("the guide has no element with %s", needle)
	}
	if strings.Contains(string(g[at+len(needle):]), needle) {
		return "", fmt.Errorf("the guide has more than one element with %s", needle)
	}
	start := strings.LastIndexByte(string(g[:at]), '<')
	end, err := elementEnd(string(g), start)
	if err != nil {
		return "", fmt.Errorf("%s: %w", needle, err)
	}
	return string(g[start:end]), nil
}

func elementEnd(src string, start int) (int, error) {
	depth := 0
	for i := start; i < len(src); {
		open := strings.IndexByte(src[i:], '<')
		if open < 0 {
			break
		}
		i += open
		if strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i:], "-->")
			if end < 0 {
				break
			}
			i += end + 3
			continue
		}
		closing := tagEnd(src, i)
		if closing < 0 {
			break
		}
		tag := src[i+1 : closing]
		name := strings.ToLower(strings.TrimLeft(tag, "/"))
		if cut := strings.IndexAny(name, " \t\r\n/"); cut >= 0 {
			name = name[:cut]
		}
		switch {
		case strings.HasPrefix(tag, "/"):
			depth--
		case !strings.HasSuffix(tag, "/") && !voidTags[name]:
			depth++
		}
		i = closing + 1
		if depth == 0 {
			return i, nil
		}
	}
	return 0, fmt.Errorf("the element is never closed")
}

func tagEnd(src string, open int) int {
	quote := byte(0)
	for i := open; i < len(src); i++ {
		c := src[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return i
		}
	}
	return -1
}

func inner(element string) string {
	return element[tagEnd(element, 0)+1 : strings.LastIndex(element, "</")]
}

func plain(markup string) string {
	return strings.Join(strings.Fields(html.UnescapeString(anyTag.ReplaceAllString(markup, " "))), " ")
}

type sample struct {
	Title, Note, Body string
}

func (g guide) sample(c component) (sample, error) {
	attr, value := "id", c.ID
	if c.LabelledBy != "" {
		attr, value = "aria-labelledby", c.LabelledBy
	}
	element, err := g.element(attr, value)
	if err != nil {
		return sample{}, err
	}
	for _, id := range c.Without {
		part, err := g.element("id", id)
		if err != nil {
			return sample{}, err
		}
		if !strings.Contains(element, part) {
			return sample{}, fmt.Errorf("%s is not inside %s", id, value)
		}
		element = strings.Replace(element, part, "", 1)
	}
	body := strings.TrimSpace(inner(element))
	const head = `<div class="section-head">`
	if !strings.HasPrefix(body, head) {
		return sample{Body: dedent(element)}, nil
	}
	end, err := elementEnd(body, 0)
	if err != nil {
		return sample{}, err
	}
	s := sample{Body: dedent(body[end:])}
	if match := heading.FindStringSubmatch(body[:end]); match != nil {
		s.Title = plain(match[1])
	}
	if match := headNote.FindStringSubmatch(body[:end]); match != nil {
		s.Note = plain(match[1])
	}
	return s, nil
}

func dedent(markup string) string {
	lines := strings.Split(strings.Trim(markup, "\n"), "\n")
	shared := -1
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if shared < 0 || indent < shared {
			shared = indent
		}
	}
	lines[0] = strings.TrimLeft(lines[0], " ")
	for i, line := range lines[1:] {
		if shared > 0 && len(line) >= shared {
			lines[i+1] = line[shared:]
		}
	}
	return strings.Join(lines, "\n")
}

type tokenNote struct {
	Usage string
	// On names the surfaces the colour is read against, and Need the contrast it must reach on each.
	On   []string
	Need float64
}

func (g guide) tokenNotes() map[string]tokenNote {
	notes := map[string]tokenNote{}
	for _, row := range tokenRow.FindAllStringSubmatch(string(g), -1) {
		note := tokenNote{Usage: plain(row[3])}
		for _, attr := range rowAttr.FindAllStringSubmatch(row[2], -1) {
			if attr[1] == "on" {
				note.On = strings.Fields(attr[2])
			} else {
				note.Need, _ = strconv.ParseFloat(attr[2], 64)
			}
		}
		notes[row[1]] = note
	}
	return notes
}

func (g guide) describeThemes(themes []*theme) error {
	list, err := g.element("id", "theme-list")
	if err != nil {
		return err
	}
	told := map[string]bool{}
	for _, item := range listItem.FindAllStringSubmatch(list, -1) {
		id, name, about := themeOf.FindStringSubmatch(item[1]), heading.FindStringSubmatch(item[1]), paraText.FindStringSubmatch(item[1])
		if id == nil || name == nil || about == nil {
			return fmt.Errorf("an entry of the guide's theme list has no theme, name or description")
		}
		for _, t := range themes {
			if t.ID == id[1] {
				t.Name, t.About = plain(name[1]), plain(about[1])
				told[t.ID] = true
			}
		}
	}
	for _, t := range themes {
		if !told[t.ID] {
			return fmt.Errorf("the guide's theme list does not show the theme %s", t.ID)
		}
	}
	return nil
}
