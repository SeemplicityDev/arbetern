package designsystem

import (
	"fmt"
	"html"
	"strings"
)

const modeSwitch = `<fieldset class="ds-modes">
<legend class="visually-hidden">Light or dark</legend>
<label><input type="radio" name="ds-mode" value="light" data-pick="mode" checked><span>Light</span></label>
<label><input type="radio" name="ds-mode" value="dark" data-pick="mode"><span>Dark</span></label>
</fieldset>
`

func (b *builder) writeComponents() error {
	for _, part := range b.cat.Components {
		guidelines, err := b.read(sourceDir + "/components/" + part.Name + ".md")
		if err != nil {
			return fmt.Errorf("%s has no guidelines: %w", part.Name, err)
		}
		var body, note string
		switch {
		case part.Chart != "":
			body = fmt.Sprintf(`<div id="chart-samples" data-chart="%s"></div>`, part.Chart)
		case part.Part != "":
			body = fmt.Sprintf(`<div class="part-sample" data-part="%s"></div>`, part.Part)
		default:
			found, err := b.guide.sample(part)
			if err != nil {
				return fmt.Errorf("%s: %w", part.Name, err)
			}
			body, note = found.Body, found.Note
		}
		if note == "" {
			note = firstSentence(guidelines)
		}
		preview, err := previewPage(part, note, body)
		if err != nil {
			return fmt.Errorf("%s: %w", part.Name, err)
		}
		dir := "components/" + part.Name
		if err := b.put(dir+"/preview.html", []byte(preview)); err != nil {
			return err
		}
		if err := b.put(dir+"/README.md", []byte(guidelines)); err != nil {
			return err
		}
		b.report.Components = append(b.report.Components, part.Name)
	}
	return nil
}

func previewPage(part component, note, body string) (string, error) {
	note = strings.ReplaceAll(note, `"`, "'")
	if strings.Contains(note, "--") || strings.Contains(part.Group, `"`) {
		return "", fmt.Errorf("its note or group cannot be written into the card's first line")
	}
	modes := modeSwitch
	if part.OwnModes {
		modes = ""
	}
	return fmt.Sprintf(`<!-- @dsCard group="%s" height=%d width=%d subtitle="%s" -->
<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>%s</title>
</head>
<body>
<main class="ds-stage guide">
%s<div class="ds-sample">
%s
</div>
</main>
</body>
</html>
`, part.Group, part.Height, part.Width, note, html.EscapeString(part.Name), modes, body), nil
}

func firstSentence(markdown string) string {
	text := strings.TrimSpace(markdown)
	if end := strings.Index(text, ". "); end >= 0 {
		text = text[:end]
	}
	if end := strings.IndexByte(text, '\n'); end >= 0 {
		text = text[:end]
	}
	return strings.TrimSuffix(text, ".")
}
