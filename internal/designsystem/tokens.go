package designsystem

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const darkSuffix = "-dark"

type theme struct {
	ID, Name, About string
	Light, Dark     map[string]string
}

type fontFace struct {
	Family       string `json:"family"`
	File         string `json:"file"`
	Weight       string `json:"weight"`
	Style        string `json:"style"`
	UnicodeRange string `json:"unicodeRange,omitempty"`
}

type palette struct {
	Themes []*theme
	// Colours are the names every theme sets, in the order the stylesheet gives them.
	Colours     []string
	Series      []string
	SeriesLight map[string]string
	SeriesDark  map[string]string
	Root        []declaration
	Fonts       []fontFace
}

var (
	themeSelector = regexp.MustCompile(`\[data-theme="([a-z0-9-]+)"\]`)
	hexColour     = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	fontURL       = regexp.MustCompile(`url\(['"]?([^'")]+)['"]?\)`)
)

func readPalette(css string) (*palette, error) {
	p := &palette{SeriesLight: map[string]string{}, SeriesDark: map[string]string{}}
	byID := map[string]*theme{}
	for _, r := range parseRules(css) {
		if r.has("@font-face") {
			face, err := readFontFace(r)
			if err != nil {
				return nil, err
			}
			p.Fonts = append(p.Fonts, face)
			continue
		}
		id, dark := "", false
		for _, selector := range r.Selectors {
			if match := themeSelector.FindStringSubmatch(selector); match != nil {
				id, dark = match[1], strings.Contains(selector, `[data-mode="dark"]`)
			}
		}
		switch {
		case id != "":
			t := byID[id]
			if t == nil {
				t = &theme{ID: id, Light: map[string]string{}, Dark: map[string]string{}}
				byID[id] = t
				p.Themes = append(p.Themes, t)
			}
			set := t.Light
			if dark {
				set = t.Dark
			}
			for _, d := range r.Declarations {
				name, isToken := strings.CutPrefix(d.Name, "--")
				if !isToken {
					continue
				}
				if !hexColour.MatchString(d.Value) {
					return nil, fmt.Errorf("theme %s sets --%s to %q, which is not a six-digit hex colour", id, name, d.Value)
				}
				set[name] = d.Value
				if len(p.Themes) == 1 && !dark {
					p.Colours = append(p.Colours, name)
				}
			}
		case r.has(":root") && len(r.Selectors) == 1:
			for _, d := range r.Declarations {
				name, isToken := strings.CutPrefix(d.Name, "--")
				switch {
				case !isToken:
				case strings.HasPrefix(name, "series-"):
					p.Series = append(p.Series, name)
					p.SeriesLight[name] = d.Value
				default:
					p.Root = append(p.Root, declaration{name, d.Value})
				}
			}
		case r.has(`[data-mode="dark"]`) && len(r.Selectors) == 1:
			for _, d := range r.Declarations {
				if name, isToken := strings.CutPrefix(d.Name, "--"); isToken {
					p.SeriesDark[name] = d.Value
				}
			}
		}
	}
	return p, p.check()
}

func (p *palette) check() error {
	if len(p.Themes) == 0 || len(p.Colours) == 0 {
		return fmt.Errorf("the stylesheet declares no theme")
	}
	for _, t := range p.Themes {
		for _, set := range []map[string]string{t.Light, t.Dark} {
			if len(set) != len(p.Colours) {
				return fmt.Errorf("theme %s sets %d colours where %s sets %d", t.ID, len(set), p.Themes[0].ID, len(p.Colours))
			}
			for _, name := range p.Colours {
				if set[name] == "" {
					return fmt.Errorf("theme %s does not set --%s for both modes", t.ID, name)
				}
			}
		}
	}
	for _, name := range p.Series {
		if !hexColour.MatchString(p.SeriesLight[name]) || !hexColour.MatchString(p.SeriesDark[name]) {
			return fmt.Errorf("--%s needs a six-digit hex colour for light and for dark", name)
		}
	}
	return nil
}

func readFontFace(r rule) (fontFace, error) {
	match := fontURL.FindStringSubmatch(r.value("src"))
	if match == nil {
		return fontFace{}, fmt.Errorf("a @font-face rule names no file")
	}
	file := match[1]
	return fontFace{
		Family:       strings.Trim(r.value("font-family"), `'"`),
		File:         "fonts/" + file[strings.LastIndexByte(file, '/')+1:],
		Weight:       r.value("font-weight"),
		Style:        r.value("font-style"),
		UnicodeRange: r.value("unicode-range"),
	}, nil
}

func luminance(hex string) float64 {
	n, _ := strconv.ParseUint(hex[1:], 16, 32)
	channel := func(v uint64) float64 {
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(n>>16) + 0.7152*channel(n>>8&255) + 0.0722*channel(n&255)
}

func contrast(a, b string) float64 {
	high, low := luminance(a), luminance(b)
	if low > high {
		high, low = low, high
	}
	return (high + 0.05) / (low + 0.05)
}
