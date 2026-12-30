package designsystem

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
)

type catalogue struct {
	Title      string       `json:"title"`
	Namespace  string       `json:"namespace"`
	Components []component  `json:"components"`
	Type       []typeGroup  `json:"type"`
	Assets     []assetGroup `json:"assets"`
	// Notes has the usage note of each size token of the stylesheet, by name.
	Notes map[string]string `json:"notes"`
}

type component struct {
	Name       string   `json:"name"`
	Group      string   `json:"group"`
	ID         string   `json:"id,omitempty"`
	LabelledBy string   `json:"labelledBy,omitempty"`
	Without    []string `json:"without,omitempty"`
	Chart      string   `json:"chart,omitempty"`
	Part       string   `json:"part,omitempty"`
	Width      int      `json:"width"`
	Height     int      `json:"height"`
	// OwnModes marks a sample that has a light and dark switch of its own.
	OwnModes bool `json:"ownModes,omitempty"`
}

type typeGroup struct {
	Name   string      `json:"name"`
	Family string      `json:"family"`
	Styles []typeStyle `json:"styles"`
}

type typeStyle struct {
	Name   string `json:"name"`
	File   string `json:"file"`
	Rule   string `json:"rule"`
	Sample string `json:"sample"`
	Usage  string `json:"usage"`
}

type assetGroup struct {
	Name string `json:"name"`
	Tile string `json:"tile"`
	// Draw names what the build draws into the group: "icons" or "marks".
	Draw  string      `json:"draw,omitempty"`
	Files []assetFile `json:"files"`
}

type assetFile struct {
	From string `json:"from"`
	As   string `json:"as"`
	Shot *Shot  `json:"shot,omitempty"`
}

var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,63}$`)

func readCatalogue(file string) (*catalogue, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var c catalogue
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if c.Title == "" || !identifier.MatchString(c.Namespace) {
		return nil, fmt.Errorf("%s: a title and a namespace are needed", file)
	}
	seen := map[string]bool{}
	for _, part := range c.Components {
		sources := 0
		for _, source := range []string{part.ID, part.LabelledBy, part.Chart, part.Part} {
			if source != "" {
				sources++
			}
		}
		switch {
		case !identifier.MatchString(part.Name) || part.Name == coverName:
			return nil, fmt.Errorf("%s: %q cannot name a component", file, part.Name)
		case seen[part.Name]:
			return nil, fmt.Errorf("%s: %s is listed twice", file, part.Name)
		case sources != 1:
			return nil, fmt.Errorf("%s: %s needs one of id, labelledBy, chart and part", file, part.Name)
		case part.Group == "" || part.Width < 240 || part.Height < 40:
			return nil, fmt.Errorf("%s: %s needs a group, a width of 240 or more and a height of 40 or more", file, part.Name)
		}
		seen[part.Name] = true
	}
	return &c, nil
}
