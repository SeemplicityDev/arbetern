package slack

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/slack-go/slack"
)

// Where a block keeps text that is shown, in the order it is laid out. Anything else in a block is searched after these.
var shownFirst = []string{"title", "subtitle", "text", "body", "subtext", "description", "caption", "fields", "elements", "rows"}

var shownAsText = map[string]bool{"title": true, "subtitle": true, "text": true, "body": true, "subtext": true, "description": true, "caption": true}

// blockLines reads what blocks show as text. It goes by the shape of a block and not by its kind, so a kind Slack adds later is read as well.
func blockLines(blocks []slack.Block) []string {
	var lines []string
	for _, b := range blocks {
		raw, err := json.Marshal(b)
		if err != nil {
			continue
		}
		var node any
		if json.Unmarshal(raw, &node) != nil {
			continue
		}
		// A picture that is a block of its own is content; one inside another block decorates it.
		if image, _ := node.(map[string]any); image["type"] == "image" {
			lines = appendLine(lines, cmp.Or(asText(image["title"]), asText(image["alt_text"])))
			continue
		}
		lines = appendShown(lines, node)
	}
	return lines
}

func appendShown(lines []string, node any) []string {
	switch n := node.(type) {
	case []any:
		for _, item := range n {
			lines = appendShown(lines, item)
		}
	case map[string]any:
		kind, _ := n["type"].(string)
		switch {
		case kind == "rich_text_list":
			return append(lines, listLines(n)...)
		case strings.HasPrefix(kind, "rich_text_"):
			return appendLine(lines, richLine(kind, n["elements"]))
		case kind == "table", kind == "data_table":
			lines = appendLine(lines, asText(n["caption"]))
			return append(lines, tableLines(n["rows"])...)
		case kind == "image":
			return lines
		}
		// What can only be pressed or filled in is not text, except a button that leads somewhere.
		if _, pressed := n["action_id"]; pressed || kind == "button" {
			if url, _ := n["url"].(string); url != "" {
				lines = append(lines, cmp.Or(asText(n["text"]), asText(n["action_id"]))+": "+url)
			}
			return lines
		}
		for _, key := range shownFirst {
			if text, ok := n[key].(string); ok && shownAsText[key] {
				lines = appendLine(lines, expandSlackLinks(text))
			} else {
				lines = appendShown(lines, n[key])
			}
		}
		rest := make([]string, 0, len(n))
		for key := range n {
			if !slices.Contains(shownFirst, key) {
				rest = append(rest, key)
			}
		}
		slices.Sort(rest)
		for _, key := range rest {
			lines = appendShown(lines, n[key])
		}
	}
	return lines
}

func appendLine(lines []string, line string) []string {
	if line = strings.TrimSpace(line); line != "" {
		lines = append(lines, line)
	}
	return lines
}

func asText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		s, _ := t["text"].(string)
		return s
	}
	return ""
}

func richLine(kind string, elements any) string {
	text := strings.TrimSpace(inline(elements))
	switch {
	case text == "":
		return ""
	case kind == "rich_text_quote":
		return "> " + strings.ReplaceAll(text, "\n", "\n> ")
	case kind == "rich_text_preformatted":
		return "```\n" + text + "\n```"
	}
	return text
}

func listLines(list map[string]any) []string {
	items, _ := list["elements"].([]any)
	depth, _ := list["indent"].(float64)
	first, _ := list["offset"].(float64)
	var lines []string
	for i, item := range items {
		section, _ := item.(map[string]any)
		text := strings.TrimSpace(inline(section["elements"]))
		if text == "" {
			continue
		}
		mark := "- "
		if list["style"] == "ordered" {
			mark = fmt.Sprintf("%d. ", int(first)+i+1)
		}
		lines = append(lines, strings.Repeat("  ", int(depth))+mark+text)
	}
	return lines
}

// inline writes the pieces of one rich text line the way Slack writes them in a message's text.
func inline(elements any) string {
	pieces, _ := elements.([]any)
	var b strings.Builder
	for _, piece := range pieces {
		p, _ := piece.(map[string]any)
		field := func(key string) string { s, _ := p[key].(string); return s }
		switch p["type"] {
		case "link":
			switch url, label := field("url"), field("text"); label {
			case "", url:
				b.WriteString(url)
			default:
				b.WriteString("<" + url + "|" + label + ">")
			}
		case "user":
			b.WriteString("<@" + field("user_id") + ">")
		case "usergroup":
			b.WriteString("<!subteam^" + field("usergroup_id") + ">")
		case "channel":
			b.WriteString("<#" + field("channel_id") + ">")
		case "broadcast":
			b.WriteString("<!" + field("range") + ">")
		case "emoji":
			b.WriteString(":" + field("name") + ":")
		case "date":
			at, _ := p["timestamp"].(float64)
			b.WriteString(cmp.Or(field("fallback"), time.Unix(int64(at), 0).UTC().Format("2006-01-02 15:04 UTC")))
		case "color":
			b.WriteString(field("value"))
		default:
			text := field("text")
			if style, _ := p["style"].(map[string]any); style["code"] == true && text != "" {
				text = "`" + text + "`"
			}
			b.WriteString(text)
		}
	}
	return b.String()
}

func tableLines(rows any) []string {
	list, _ := rows.([]any)
	var lines []string
	for _, row := range list {
		cells, _ := row.([]any)
		texts := make([]string, 0, len(cells))
		for _, cell := range cells {
			c, _ := cell.(map[string]any)
			text := asText(c["text"])
			switch {
			case text != "":
			case c["elements"] != nil:
				text = strings.Join(appendShown(nil, c["elements"]), " ")
			case c["value"] != nil:
				text = fmt.Sprint(c["value"])
			}
			texts = append(texts, strings.TrimSpace(text))
		}
		if strings.Join(texts, "") != "" {
			lines = append(lines, strings.Join(texts, " | "))
		}
	}
	return lines
}
