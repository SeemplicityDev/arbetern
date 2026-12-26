package designsystem

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type themeRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type colourToken struct {
	Name  string            `json:"name"`
	Value map[string]string `json:"value"`
	Usage string            `json:"usage"`
}

type sizeToken struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Usage string `json:"usage"`
}

type tokenList struct {
	Tokens []sizeToken `json:"tokens"`
}

type textStyle struct {
	Name          string  `json:"name"`
	FontSize      string  `json:"fontSize"`
	LineHeight    float64 `json:"lineHeight"`
	FontWeight    int     `json:"fontWeight"`
	LetterSpacing string  `json:"letterSpacing,omitempty"`
	Sample        string  `json:"sample"`
	Usage         string  `json:"usage"`
}

type textGroup struct {
	Name   string      `json:"name"`
	Family string      `json:"family"`
	Styles []textStyle `json:"styles"`
}

type tokensDoc struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Color   struct {
		Themes []themeRef    `json:"themes"`
		Tokens []colourToken `json:"tokens"`
	} `json:"color"`
	Type struct {
		Fonts    []fontFace        `json:"fonts"`
		Families map[string]string `json:"families"`
		Groups   []textGroup       `json:"groups"`
	} `json:"type"`
	Radius tokenList         `json:"radius"`
	Layout tokenList         `json:"layout"`
	Meta   map[string]string `json:"meta"`
}

var fontShorthand = regexp.MustCompile(`^(?:(\d{3}) )?(\d+(?:\.\d+)?px)(?:/([0-9.]+))? `)

func (b *builder) writeTokens() error {
	p := b.palette
	doc := tokensDoc{Name: b.cat.Title, Version: 1}
	for _, t := range p.Themes {
		doc.Color.Themes = append(doc.Color.Themes, themeRef{t.ID, t.Name})
	}
	for _, name := range p.Colours {
		note, noted := b.notes[name]
		if !noted || note.Usage == "" {
			return fmt.Errorf("the guide's colour table has no row for --%s, so the colour has no usage note", name)
		}
		light, dark := map[string]string{}, map[string]string{}
		for _, t := range p.Themes {
			light[t.ID], dark[t.ID] = t.Light[name], t.Dark[name]
		}
		doc.Color.Tokens = append(doc.Color.Tokens,
			colourToken{name, light, note.Usage + "." + grounds(note, "")},
			colourToken{name + darkSuffix, dark, note.Usage + ", in dark mode." + grounds(note, darkSuffix)})
	}
	for i, name := range p.Series {
		light, dark := map[string]string{}, map[string]string{}
		for _, t := range p.Themes {
			light[t.ID], dark[t.ID] = p.SeriesLight[name], p.SeriesDark[name]
		}
		usage := fmt.Sprintf("Series %d of a chart with several series. The same in every theme.", i+1)
		doc.Color.Tokens = append(doc.Color.Tokens,
			colourToken{name, light, usage},
			colourToken{name + darkSuffix, dark, strings.Replace(usage, ".", ", in dark mode.", 1)})
	}

	doc.Type.Fonts = p.Fonts
	doc.Type.Families = map[string]string{}
	for _, d := range p.Root {
		family, isFont := strings.CutPrefix(d.Name, "font-")
		if isFont {
			doc.Type.Families[family] = strings.ReplaceAll(d.Value, "'", `"`)
			continue
		}
		usage := b.cat.Notes[d.Name]
		if usage == "" {
			return fmt.Errorf("%s/catalogue.json has no note for --%s", sourceDir, d.Name)
		}
		list := &doc.Layout
		if strings.HasPrefix(d.Name, "radius-") {
			list = &doc.Radius
		}
		list.Tokens = append(list.Tokens, sizeToken{d.Name, d.Value, usage})
	}
	groups, err := b.textGroups()
	if err != nil {
		return err
	}
	doc.Type.Groups = groups
	doc.Meta = map[string]string{"source": "code", "generator": "cmd/design-system", "built": b.Now.UTC().Format("2006-01-02")}
	if b.Commit != "" {
		doc.Meta["commit"] = b.Commit
	}
	return b.putJSON("tokens.json", doc)
}

func grounds(note tokenNote, suffix string) string {
	if len(note.On) == 0 {
		return ""
	}
	on := make([]string, len(note.On))
	for i, surface := range note.On {
		on[i] = surface + suffix
	}
	return fmt.Sprintf(" Read on %s, at %s to 1 or more.", strings.Join(on, " and "), strconv.FormatFloat(note.Need, 'g', -1, 64))
}

func (b *builder) textGroups() ([]textGroup, error) {
	sheets := map[string][]rule{}
	rulesOf := func(file string) ([]rule, error) {
		if sheets[file] == nil {
			css, err := b.read(file)
			if err != nil {
				return nil, err
			}
			sheets[file] = parseRules(css)
		}
		return sheets[file], nil
	}
	base, err := rulesOf(baseFile)
	if err != nil {
		return nil, err
	}
	body, err := ruleFor(base, "body")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", baseFile, err)
	}
	var groups []textGroup
	for _, group := range b.cat.Type {
		out := textGroup{Name: group.Name, Family: group.Family}
		for _, style := range group.Styles {
			rules, err := rulesOf(style.File)
			if err != nil {
				return nil, err
			}
			found, err := ruleFor(rules, style.Rule)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", style.File, err)
			}
			text, err := readTextStyle(found, body)
			if err != nil {
				return nil, fmt.Errorf("%s, %s: %w", style.File, style.Rule, err)
			}
			text.Name, text.Sample, text.Usage = style.Name, style.Sample, style.Usage
			out.Styles = append(out.Styles, text)
		}
		groups = append(groups, out)
	}
	return groups, nil
}

func readTextStyle(r, body rule) (textStyle, error) {
	var style textStyle
	// What the rule leaves unset is what the page's text has.
	for _, from := range []rule{body, r} {
		if match := fontShorthand.FindStringSubmatch(from.value("font")); match != nil {
			if match[1] != "" {
				style.FontWeight, _ = strconv.Atoi(match[1])
			}
			style.FontSize = match[2]
			if match[3] != "" {
				style.LineHeight, _ = strconv.ParseFloat(match[3], 64)
			}
		}
		if size := from.value("font-size"); size != "" {
			style.FontSize = size
		}
		if height := from.value("line-height"); height != "" {
			parsed, err := strconv.ParseFloat(height, 64)
			if err != nil {
				return style, fmt.Errorf("line-height %q is not a plain number", height)
			}
			style.LineHeight = parsed
		}
		if weight := from.value("font-weight"); weight != "" {
			parsed, err := strconv.Atoi(weight)
			if err != nil {
				return style, fmt.Errorf("font-weight %q is not a number", weight)
			}
			style.FontWeight = parsed
		}
	}
	if spacing := r.value("letter-spacing"); spacing != "" {
		style.LetterSpacing = strings.Replace(spacing, "-.", "-0.", 1)
	}
	if style.FontSize == "" || style.LineHeight == 0 || style.FontWeight == 0 {
		return style, fmt.Errorf("no size, line height or weight could be read")
	}
	return style, nil
}

func (b *builder) themesSection() string {
	var out strings.Builder
	out.WriteString("# Themes and contrast\n\n")
	fmt.Fprintf(&out, "Each person picks one of %d themes, and light, dark or the computer's setting. A theme sets the same %d colours for light and for dark, and nothing else. ", len(b.palette.Themes), len(b.palette.Colours))
	out.WriteString("In `tokens.json` a dark value has the light name with `-dark` added, and `components/bundle.css` puts it in the light name's place under `[data-mode=\"dark\"]`.\n\n")
	out.WriteString("The contrast column is worked out from the values: the lowest ratio against the surfaces the colour is read on, for light and for dark. Text needs 4.5 to 1. Borders, the focus ring and today's column need 3 to 1.\n")
	for _, t := range b.palette.Themes {
		fmt.Fprintf(&out, "\n## %s\n\n%s\n\n| Colour | Used for | Light | Dark | Read on | Contrast, light and dark |\n| --- | --- | --- | --- | --- | --- |\n", t.Name, t.About)
		for _, name := range b.palette.Colours {
			note := b.notes[name]
			on, reached := "", ""
			if len(note.On) > 0 {
				on = "`" + strings.Join(note.On, "`, `") + "`"
				reached = lowest(t.Light, name, note) + " and " + lowest(t.Dark, name, note)
				if !reaches(t.Light, name, note) || !reaches(t.Dark, name, note) {
					reached += fmt.Sprintf(", below %g", note.Need)
				}
			}
			fmt.Fprintf(&out, "| `%s` | %s | `%s` | `%s` | %s | %s |\n", name, note.Usage, t.Light[name], t.Dark[name], on, reached)
		}
	}
	out.WriteString("\n## Chart series\n\nThe same in every theme. A chart gives them out in this order and never makes a ninth.\n\n| Colour | Light | Dark |\n| --- | --- | --- |\n")
	for _, name := range b.palette.Series {
		fmt.Fprintf(&out, "| `%s` | `%s` | `%s` |\n", name, b.palette.SeriesLight[name], b.palette.SeriesDark[name])
	}
	return out.String()
}

func lowestRatio(set map[string]string, name string, note tokenNote) float64 {
	ratio := math.Inf(1)
	for _, surface := range note.On {
		ratio = math.Min(ratio, contrast(set[name], set[surface]))
	}
	return ratio
}

func lowest(set map[string]string, name string, note tokenNote) string {
	return strconv.FormatFloat(math.Floor(lowestRatio(set, name, note)*10)/10, 'f', 1, 64)
}

func reaches(set map[string]string, name string, note tokenNote) bool {
	return lowestRatio(set, name, note) >= note.Need
}

func (b *builder) shortfalls() []string {
	var short []string
	for _, t := range b.palette.Themes {
		for _, mode := range []struct {
			name string
			set  map[string]string
		}{{"light", t.Light}, {"dark", t.Dark}} {
			for _, name := range b.palette.Colours {
				if note := b.notes[name]; len(note.On) > 0 && !reaches(mode.set, name, note) {
					short = append(short, fmt.Sprintf("%s %s: --%s reaches %s, below %g", t.ID, mode.name, name, lowest(mode.set, name, note), note.Need))
				}
			}
		}
	}
	return short
}
