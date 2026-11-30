package images

import (
	"image"
	"image/color"
	"testing"
)

func solid(c color.RGBA, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, c)
		}
	}
	return img
}

func TestDominantColors(t *testing.T) {
	cases := map[string]color.RGBA{
		"black": {15, 15, 15, 255}, "white": {250, 250, 250, 255}, "red": {210, 30, 30, 255}, "navy": {20, 30, 90, 255},
		"blue": {40, 130, 220, 255}, "yellow": {250, 210, 60, 255}, "pink": {240, 70, 130, 255}, "brown": {100, 60, 30, 255},
	}
	for want, c := range cases {
		got := DominantColors(solid(c, 100, 100), 3)
		if len(got) != 1 || got[0] != want {
			t.Errorf("%v -> %v, want %s", c, got, want)
		}
	}

	img := solid(color.RGBA{255, 255, 255, 255}, 120, 120)
	for x := 60; x < 120; x++ {
		for y := 0; y < 120; y++ {
			img.Set(x, y, color.RGBA{200, 30, 30, 255})
		}
	}
	got := DominantColors(img, 3)
	if len(got) != 2 || got[0] != "red" && got[0] != "white" {
		t.Errorf("two colours = %v", got)
	}
	if got := DominantColors(img, 1); len(got) != 1 {
		t.Errorf("max = %v", got)
	}

	bg := solid(color.RGBA{0, 200, 0, 255}, 100, 100)
	for x := 20; x < 80; x++ {
		for y := 20; y < 80; y++ {
			bg.Set(x, y, color.RGBA{10, 10, 10, 255})
		}
	}
	if got := DominantColors(bg, 3); len(got) != 1 || got[0] != "black" {
		t.Errorf("edges should be ignored: %v", got)
	}

	transparent := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	if got := DominantColors(transparent, 3); got != nil {
		t.Errorf("transparent = %v", got)
	}
	if got := DominantColors(image.NewRGBA(image.Rect(0, 0, 0, 0)), 3); got != nil {
		t.Error("empty")
	}
}
