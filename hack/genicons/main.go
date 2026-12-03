// Command genicons draws the app icons for the web manifest: the same
// mark as icon.svg (a rounded frame with a plus inside), as flat PNGs at
// the sizes "Add to Home Screen" asks for. Run from the repo root:
//
//	go run ./hack/genicons internal/control/web
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
)

var (
	bg     = color.NRGBA{R: 0xf6, G: 0xf7, B: 0xf9, A: 0xff}
	accent = color.NRGBA{R: 0x3b, G: 0x6f, B: 0xd8, A: 0xff}
)

// rounded fills the pixels inside r whose corners (of the given radius)
// they are within.
func rounded(img *image.NRGBA, r image.Rectangle, rad int, c color.NRGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			dx, dy := 0, 0
			switch {
			case x < r.Min.X+rad && y < r.Min.Y+rad:
				dx, dy = r.Min.X+rad-x, r.Min.Y+rad-y
			case x >= r.Max.X-rad && y < r.Min.Y+rad:
				dx, dy = x-r.Max.X+rad+1, r.Min.Y+rad-y
			case x < r.Min.X+rad && y >= r.Max.Y-rad:
				dx, dy = r.Min.X+rad-x, y-r.Max.Y+rad+1
			case x >= r.Max.X-rad && y >= r.Max.Y-rad:
				dx, dy = x-r.Max.X+rad+1, y-r.Max.Y+rad+1
			}
			if dx*dx+dy*dy <= rad*rad {
				img.SetNRGBA(x, y, c)
			}
		}
	}
}

func icon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	// The whole square is the background: maskable icons get cropped to a
	// circle or squircle, and the mark must survive that.
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetNRGBA(x, y, bg)
		}
	}
	u := size / 24 // the icon.svg grid, scaled
	frame := image.Rect(3*u, 3*u, 21*u, 21*u)
	rounded(img, frame, 4*u, accent)
	hole := image.Rect(5*u, 5*u, 19*u, 19*u)
	rounded(img, hole, 2*u, bg)
	// The plus: same bars as the svg, a touch thicker so it reads at 192.
	rounded(img, image.Rect(8*u, 11*u, 16*u, 13*u), u, accent)
	rounded(img, image.Rect(11*u, 8*u, 13*u, 16*u), u, accent)
	return img
}

func main() {
	dir := "internal/control/web"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	for _, size := range []int{192, 512} {
		path := fmt.Sprintf("%s/icon-%d.png", dir, size)
		// #nosec -- a tool: the directory is the caller's own argument and
		// the file names are fixed here; there is nothing to traverse to.
		f, err := os.Create(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := png.Encode(f, icon(size)); err != nil {
			_ = f.Close()
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := f.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(path)
	}
}
