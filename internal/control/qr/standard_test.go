package qr

import (
	"bytes"
	"image/png"
	"testing"
)

// The round-trip decode proves the encoder is self-consistent; these
// tests pin it to the standard itself, because a self-consistent symbol
// a scanner cannot read is worth nothing. The numbers are the
// ISO/IEC 18004 module counts and codeword totals per version.

// standardTotals is the codeword count per version (data + error
// correction) and the remainder bits that pad the last column pair.
var standardTotals = map[int]struct{ codewords, remainder int }{
	1: {26, 0}, 2: {44, 7}, 3: {70, 7}, 4: {100, 7}, 5: {134, 7},
	6: {172, 7}, 7: {196, 0}, 8: {242, 0}, 9: {292, 0}, 10: {346, 0},
}

func TestFunctionAreasMatchStandard(t *testing.T) {
	for ver, want := range standardTotals {
		fn := functionMap(ver)
		size := 4*ver + 17
		data := 0
		for r := 0; r < size; r++ {
			for c := 0; c < size; c++ {
				if !fn[r][c] {
					data++
				}
			}
		}
		if wantBits := want.codewords*8 + want.remainder; data != wantBits {
			t.Errorf("version %d: %d data modules, the standard leaves %d (%d codewords + %d remainder bits)",
				ver, data, wantBits, want.codewords, want.remainder)
		}
	}
}

func TestSeparatorsStayLight(t *testing.T) {
	for _, in := range []string{"x", "https://192.168.1.10:8443/pair?code=QFK4M7YD", string(bytes.Repeat([]byte("z"), 200))} {
		m, err := Encode([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range [][2]int{{3, 3}, {3, m.Size - 4}, {m.Size - 4, 3}} {
			for dr := -4; dr <= 4; dr++ {
				for dc := -4; dc <= 4; dc++ {
					if max(abs(dr), abs(dc)) != 4 {
						continue
					}
					r, col := c[0]+dr, c[1]+dc
					if r < 0 || r >= m.Size || col < 0 || col >= m.Size {
						continue
					}
					if m.At(r, col) {
						t.Errorf("%d bytes: dark module in the separator at (%d,%d): a scanner reads finders by their light ring", len(in), r, col)
					}
				}
			}
		}
	}
}

func TestVersionTableTotals(t *testing.T) {
	for ver, want := range standardTotals {
		spec := versions[ver]
		if total := spec.dataWords() + spec.blocks()*spec.ecPerBlock; total != want.codewords {
			t.Errorf("version %d: table holds %d codewords, the standard says %d", ver, total, want.codewords)
		}
	}
}

// TestPNGOrientation checks the PNG the package draws against the
// matrix the way a camera would read it: x across the columns, y down
// the rows, quiet zone white.
func TestPNGOrientation(t *testing.T) {
	m, err := Encode([]byte("https://hcc.home.arpa:7443/pair?code=ZR2T6BQX"))
	if err != nil {
		t.Fatal(err)
	}
	const scale, quiet = 8, 4
	data, err := PNG(m, scale, quiet)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if want := (m.Size + 2*quiet) * scale; img.Bounds().Dx() != want || img.Bounds().Dy() != want {
		t.Fatalf("image %dx%d, want %d", img.Bounds().Dx(), img.Bounds().Dy(), want)
	}
	for _, probe := range [][2]int{{0, 0}, {0, m.Size - 1}, {m.Size - 1, 0}, {m.Size - 1, m.Size - 1}, {m.Size / 2, m.Size / 2}, {3, m.Size / 2}} {
		row, col := probe[0], probe[1]
		c := img.At((quiet+col)*scale+scale/2, (quiet+row)*scale+scale/2)
		r, _, b, _ := c.RGBA()
		dark := r < 0x8000 && b < 0x8000
		if dark != m.At(row, col) {
			t.Errorf("pixel for module (row %d, col %d): dark=%v, matrix says %v - the image is transposed", row, col, dark, m.At(row, col))
		}
	}
	if c := img.At(quiet*scale/2, quiet*scale/2); func() bool { r, _, b, _ := c.RGBA(); return r < 0x8000 || b < 0x8000 }() {
		t.Error("the quiet zone is not white")
	}
}
