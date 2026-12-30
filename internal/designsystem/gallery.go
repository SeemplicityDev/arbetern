package designsystem

import "fmt"

// Shot says how cmd/design-pictures takes a picture of a page.
type Shot struct {
	// At is the page's address.
	At    string `json:"at"`
	Theme string `json:"theme"`
	Mode  string `json:"mode"`
	// Height is how much of the page shows, in CSS pixels; 0 is all of it.
	Height int `json:"height"`
	// EveryTheme puts the page in each theme, light and dark, on one sheet.
	EveryTheme bool `json:"everyTheme,omitempty"`
	// Answers stand in for the guide's sample answers at the paths they name.
	Answers map[string]any `json:"answers,omitempty"`
}

// Picture is a picture of a whole page; File is its path in the checkout.
type Picture struct {
	File string
	Shot
}

// Theme is a theme as the guide describes it.
type Theme struct{ ID, Name, About string }

// Gallery is what the design system shows of whole pages, and the themes they come in.
type Gallery struct {
	Pictures []Picture
	Themes   []Theme
}

// ReadGallery reads the catalogue's pictures and the themes of the checkout at root.
func ReadGallery(root string) (Gallery, error) {
	b := &builder{Options: Options{Root: root}}
	if err := b.readSources(); err != nil {
		return Gallery{}, err
	}
	var g Gallery
	known := map[string]bool{}
	for _, t := range b.palette.Themes {
		g.Themes = append(g.Themes, Theme{t.ID, t.Name, t.About})
		known[t.ID] = true
	}
	for _, group := range b.cat.Assets {
		for _, file := range group.Files {
			if file.Shot == nil {
				continue
			}
			if s := *file.Shot; s.At == "" || !s.EveryTheme && (!known[s.Theme] || s.Mode != "light" && s.Mode != "dark") {
				return Gallery{}, fmt.Errorf("%s needs an address, one of the themes, and light or dark", file.From)
			}
			g.Pictures = append(g.Pictures, Picture{file.From, *file.Shot})
		}
	}
	return g, nil
}
