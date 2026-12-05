package assets

import (
	"bytes"
	"flag"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// The home-screen icons in static/icons/ are drawn by drawIcon below and committed. This test
// redraws them and fails if a committed file differs, so the files can always be reproduced.
// After changing drawIcon, regenerate them with:
//
//	go test ./assets -run TestIcons -update-icons
var updateIcons = flag.Bool("update-icons", false, "rewrite static/icons/ from drawIcon")

// iconSizes are the sizes linked from the page and the manifest: 180 for iOS's
// apple-touch-icon, 192 and 512 for the web app manifest.
var iconSizes = []int{180, 192, 512}

// Icon colours: the dark background and light text of assets/static/app.css. internal/web
// uses the same values for theme-color (manifest.go); keep the three in step.
var (
	iconBackground = color.RGBA{0x11, 0x11, 0x11, 0xff}
	iconForeground = color.RGBA{0xe6, 0xe6, 0xe6, 0xff}
)

// iconSamples is the supersampling grid per pixel (4x4), which smooths the curve's edges.
const iconSamples = 4

// drawIcon draws a placeholder mark: a "D" built from a bar and a half ring on a dark
// square. The mark stays inside the middle 60%, so platforms that crop icons to a circle or
// rounded square don't clip it.
func drawIcon(size int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	// In units of the icon's width.
	const (
		left, top, bottom = 0.30, 0.25, 0.75
		bar               = 0.09 // stroke width of the bar and the ring
		radius            = (bottom - top) / 2
		centreX           = 0.45
	)
	inside := func(x, y float64) bool {
		x, y = x/s, y/s
		if y < top || y > bottom || x < left {
			return false
		}
		if x <= left+bar {
			return true // the upright
		}
		if x <= centreX {
			return y <= top+bar || y >= bottom-bar // top and bottom strokes
		}
		dx, dy := x-centreX, y-(top+radius)
		d2 := dx*dx + dy*dy
		return d2 <= radius*radius && d2 >= (radius-bar)*(radius-bar) // the curve
	}
	for py := range size {
		for px := range size {
			hits := 0
			for sy := range iconSamples {
				for sx := range iconSamples {
					x := float64(px) + (float64(sx)+0.5)/iconSamples
					y := float64(py) + (float64(sy)+0.5)/iconSamples
					if inside(x, y) {
						hits++
					}
				}
			}
			img.SetRGBA(px, py, blend(iconBackground, iconForeground,
				float64(hits)/(iconSamples*iconSamples)))
		}
	}
	return img
}

func blend(from, to color.RGBA, t float64) color.RGBA {
	mix := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*t + 0.5) }
	return color.RGBA{mix(from.R, to.R), mix(from.G, to.G), mix(from.B, to.B), 0xff}
}

func TestIcons(t *testing.T) {
	for _, size := range iconSizes {
		var want bytes.Buffer
		if err := png.Encode(&want, drawIcon(size)); err != nil {
			t.Fatalf("encode %d: %v", size, err)
		}
		name := "icons/icon-" + strconv.Itoa(size) + ".png"
		if *updateIcons {
			path := filepath.Join("static", filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, want.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := fs.ReadFile(Static(), name)
		if err != nil {
			t.Fatalf("%s not embedded (run with -update-icons): %v", name, err)
		}
		if !bytes.Equal(got, want.Bytes()) {
			t.Errorf("%s differs from drawIcon(%d); run with -update-icons", name, size)
		}
	}
}
