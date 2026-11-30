package images

import (
	"image"
	"math"
	"sort"
)

// Palette maps the app's colour keys to reference sRGB values. Detection
// finds the nearest key for each sampled pixel and returns the keys that
// cover a meaningful share of the garment.
var Palette = map[string][3]float64{
	"black": {20, 20, 20}, "white": {240, 240, 240}, "grey": {128, 128, 128}, "beige": {216, 195, 165}, "brown": {107, 68, 35},
	"red": {200, 40, 40}, "orange": {240, 125, 0}, "yellow": {250, 200, 50}, "green": {56, 142, 60}, "blue": {30, 120, 210},
	"navy": {26, 35, 100}, "purple": {123, 31, 162}, "pink": {236, 64, 122}, "gold": {201, 162, 39}, "silver": {176, 176, 176},
}

// DominantColors samples the centre of the image (edges are usually
// background) and returns up to max palette keys covering at least 15% of
// the samples, most common first.
func DominantColors(img image.Image, max int) []string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil
	}
	x0, x1 := b.Min.X+w/5, b.Max.X-w/5
	y0, y1 := b.Min.Y+h/5, b.Max.Y-h/5
	step := int(math.Max(1, float64(min(w, h))/60))
	counts := map[string]int{}
	total := 0
	for y := y0; y < y1; y += step {
		for x := x0; x < x1; x += step {
			r, g, bl, a := img.At(x, y).RGBA()
			if a < 0x8000 {
				continue
			}
			key := nearest(float64(r>>8), float64(g>>8), float64(bl>>8))
			counts[key]++
			total++
		}
	}
	if total == 0 {
		return nil
	}
	type kv struct {
		k string
		n int
	}
	var list []kv
	for k, n := range counts {
		if float64(n)/float64(total) >= 0.15 {
			list = append(list, kv{k, n})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].n > list[j].n || (list[i].n == list[j].n && list[i].k < list[j].k) })
	var out []string
	for i, e := range list {
		if i >= max {
			break
		}
		out = append(out, e.k)
	}
	return out
}

// nearest compares in a perceptually weighted RGB space (redmean).
func nearest(r, g, b float64) string {
	best, bestD := "", math.MaxFloat64
	for k, p := range Palette {
		rm := (r + p[0]) / 2
		dr, dg, db := r-p[0], g-p[1], b-p[2]
		d := (2+rm/256)*dr*dr + 4*dg*dg + (2+(255-rm)/256)*db*db
		if d < bestD || (d == bestD && k < best) {
			best, bestD = k, d
		}
	}
	return best
}
