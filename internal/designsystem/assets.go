package designsystem

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	iconBlock = regexp.MustCompile(`(?s)const PATHS = \{\n(.*?)\n\};`)
	iconLine  = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z0-9]*): '([^']+)',$`)
	logoShape = regexp.MustCompile(`<(path|circle) class="(logo-[a-z]+)"([^>]*)>`)
	viewBox   = regexp.MustCompile(`viewBox="([-0-9. ]+)"`)
	tokenUse  = regexp.MustCompile(`var\(--([a-z0-9-]+)\)`)
)

func (b *builder) writeAssets() error {
	for _, group := range b.cat.Assets {
		dir := "assets/" + group.Name + "/"
		if err := b.copy(sourceDir+"/assets/"+group.Name+".md", dir+"README.md"); err != nil {
			return fmt.Errorf("the asset group %s has no notes: %w", group.Name, err)
		}
		var drawn map[string]string
		var order []string
		var err error
		switch group.Draw {
		case "icons":
			drawn, order, err = b.icons()
		case "marks":
			drawn, order, err = b.marks()
		case "":
		default:
			err = fmt.Errorf("the asset group %s asks for %q, which nothing draws", group.Name, group.Draw)
		}
		if err != nil {
			return err
		}
		for _, name := range order {
			if err := b.put(dir+name, []byte(drawn[name])); err != nil {
				return err
			}
		}
		for _, file := range group.Files {
			if err := b.copy(file.From, dir+file.As); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *builder) icons() (map[string]string, []string, error) {
	source, err := b.read(iconsFile)
	if err != nil {
		return nil, nil, err
	}
	block := iconBlock.FindStringSubmatch(source)
	if block == nil {
		return nil, nil, fmt.Errorf("%s has no PATHS table", iconsFile)
	}
	css, err := b.read(baseFile)
	if err != nil {
		return nil, nil, err
	}
	style, err := ruleFor(parseRules(css), ".icon")
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", baseFile, err)
	}
	// A picture cannot take the colour of the text around it.
	ink := b.palette.Themes[0].Light["ink"]
	files, order := map[string]string{}, []string{}
	for _, line := range strings.Split(block[1], "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		entry := iconLine.FindStringSubmatch(line)
		if entry == nil {
			return nil, nil, fmt.Errorf("%s: this line of PATHS is not one icon: %s", iconsFile, strings.TrimSpace(line))
		}
		name := entry[1] + ".svg"
		files[name] = fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="%s" stroke-width="%s" stroke-linecap="%s" stroke-linejoin="%s"><path d="%s"/></svg>`+"\n",
			ink, style.value("stroke-width"), style.value("stroke-linecap"), style.value("stroke-linejoin"), entry[2])
		order = append(order, name)
	}
	return files, order, nil
}

func (b *builder) marks() (map[string]string, []string, error) {
	brand, err := b.guide.element("class", "menu-brand")
	if err != nil {
		return nil, nil, err
	}
	box := viewBox.FindStringSubmatch(brand)
	shapes := logoShape.FindAllStringSubmatch(brand, -1)
	if box == nil || len(shapes) == 0 {
		return nil, nil, fmt.Errorf("the guide's menu shows no logo")
	}
	var edges [4]float64
	for i, field := range strings.Fields(box[1]) {
		if i < 4 {
			edges[i], _ = strconv.ParseFloat(field, 64)
		}
	}
	css, err := b.read(baseFile)
	if err != nil {
		return nil, nil, err
	}
	rules := parseRules(css)
	colours := b.palette.Themes[0].Light
	draw := func(onPage bool) (string, error) {
		var out strings.Builder
		for _, shape := range shapes {
			paint := map[string]string{}
			selectors := []string{"." + shape[2]}
			if onPage {
				selectors = append(selectors, ".logo.on-page ."+shape[2])
			}
			for _, selector := range selectors {
				found, err := ruleFor(rules, selector)
				if err != nil {
					return "", fmt.Errorf("%s: %w", baseFile, err)
				}
				for _, d := range found.Declarations {
					paint[d.Name] = tokenUse.ReplaceAllStringFunc(d.Value, func(use string) string {
						return colours[tokenUse.FindStringSubmatch(use)[1]]
					})
				}
			}
			fmt.Fprintf(&out, "<%s%s", shape[1], strings.TrimSuffix(shape[3], "/"))
			for _, name := range []string{"fill", "stroke", "stroke-width", "stroke-linejoin"} {
				if paint[name] != "" {
					fmt.Fprintf(&out, ` %s="%s"`, name, paint[name])
				}
			}
			out.WriteString("/>")
		}
		return out.String(), nil
	}
	onPage, err := draw(true)
	if err != nil {
		return nil, nil, err
	}
	onMenu, err := draw(false)
	if err != nil {
		return nil, nil, err
	}
	pad := edges[2] / 5
	side := edges[2] + 2*pad
	files := map[string]string{
		"mark.svg": fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%g" height="%g" viewBox="%s">%s</svg>`+"\n", edges[2]*4, edges[3]*4, box[1], onPage),
		"mark-on-menu.svg": fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%g" height="%g" viewBox="%g %g %g %g"><rect x="%g" y="%g" width="%g" height="%g" rx="%.2f" fill="%s"/>%s</svg>`+"\n",
			side*4, side*4, edges[0]-pad, edges[1]-pad, side, side, edges[0]-pad, edges[1]-pad, side, side, side/6, colours["frame"], onMenu),
	}
	return files, []string{"mark.svg", "mark-on-menu.svg"}, nil
}
