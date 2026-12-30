package main

import (
	"bytes"
	"cmp"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
)

const (
	mostColours = 256
	keptColours = 96
)

type shade struct{ r, g, b int }

func (a shade) from(b shade) int {
	r, g, bl := a.r-b.r, a.g-b.g, a.b-b.b
	return r*r + g*g + bl*bl
}

func nearest(palette []shade, c shade) (at, distance int) {
	distance = 1 << 30
	for i, p := range palette {
		if d := c.from(p); d < distance {
			at, distance = i, d
		}
	}
	return at, distance
}

func fewerColours(picture []byte) ([]byte, error) {
	shown, err := png.Decode(bytes.NewReader(picture))
	if err != nil {
		return nil, err
	}
	bounds := shown.Bounds()
	from := image.NewRGBA(bounds)
	draw.Draw(from, bounds, shown, bounds.Min, draw.Src)
	count := map[shade]int{}
	for i := 0; i < len(from.Pix); i += 4 {
		count[shade{int(from.Pix[i]), int(from.Pix[i+1]), int(from.Pix[i+2])}]++
	}
	common := make([]shade, 0, len(count))
	for c := range count {
		common = append(common, c)
	}
	slices.SortFunc(common, func(a, b shade) int {
		return cmp.Or(count[b]-count[a], a.r-b.r, a.g-b.g, a.b-b.b)
	})
	// The commonest colours stay exactly as they are. Rounds of ever smaller steps then give the rare ones, such as
	// those of a small logo, a colour near them.
	palette := slices.Clone(common[:min(keptColours, len(common))])
	for step := 32; step > 0; step /= 2 {
		for _, c := range common {
			if len(palette) == mostColours {
				break
			}
			if _, distance := nearest(palette, c); distance >= step*step {
				palette = append(palette, c)
			}
		}
	}
	colours := make(color.Palette, len(palette))
	for i, c := range palette {
		colours[i] = color.RGBA{uint8(c.r), uint8(c.g), uint8(c.b), 255}
	}
	place := make(map[shade]uint8, len(common))
	for _, c := range common {
		at, _ := nearest(palette, c)
		place[c] = uint8(at)
	}
	to := image.NewPaletted(bounds, colours)
	for i := range to.Pix {
		to.Pix[i] = place[shade{int(from.Pix[i*4]), int(from.Pix[i*4+1]), int(from.Pix[i*4+2])}]
	}
	var out bytes.Buffer
	err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, to)
	return out.Bytes(), err
}
