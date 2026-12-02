package qr

// PNG draws a symbol as an image: scale pixels per module with a quiet
// zone around it. x runs across the columns and y down the rows, the
// way a camera reads it.

import (
	"bytes"
	"image"
	"image/color"
	imgdraw "image/draw"
	"image/png"
)

// PNG draws m as a PNG image: scale pixels per module, quiet modules of
// white around it.
func PNG(m *Matrix, scale, quiet int) ([]byte, error) {
	size := (m.Size + 2*quiet) * scale
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	imgdraw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, imgdraw.Src)
	black := image.NewUniform(color.Black)
	for row := 0; row < m.Size; row++ {
		for col := 0; col < m.Size; col++ {
			if !m.At(row, col) {
				continue
			}
			dr := image.Rect((quiet+col)*scale, (quiet+row)*scale, (quiet+col+1)*scale, (quiet+row+1)*scale)
			imgdraw.Draw(img, dr, black, image.Point{}, imgdraw.Src)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
