package qr

import (
	"bytes"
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

// TestRowsShape checks what the page draws from: one string per row,
// "1" dark and "0" light, row-major, so a canvas reading rows[r][c]
// gets the module a camera would see at x=c, y=r - never transposed.
func TestRowsShape(t *testing.T) {
	m, err := Encode([]byte("https://hcc.home.arpa:7443/pair?code=ZR2T6BQX"))
	if err != nil {
		t.Fatal(err)
	}
	rows := m.Rows()
	if len(rows) != m.Size {
		t.Fatalf("rows: %d, want %d", len(rows), m.Size)
	}
	for r, row := range rows {
		if len(row) != m.Size {
			t.Fatalf("row %d: %d modules, want %d", r, len(row), m.Size)
		}
		for c, ch := range row {
			if ch != '0' && ch != '1' {
				t.Fatalf("row %d column %d: %q, want 0 or 1", r, c, ch)
			}
			if (ch == '1') != m.At(r, c) {
				t.Fatalf("row %d column %d: %q, matrix says %v", r, c, ch, m.At(r, c))
			}
		}
	}
	// The three finder patterns are the standard's 7x7 squares: if the
	// rows were transposed or mirrored, at least one corner would miss.
	for _, corner := range [][2]int{{0, 0}, {0, m.Size - 7}, {m.Size - 7, 0}} {
		r0, c0 := corner[0], corner[1]
		for i := 0; i < 7; i++ {
			for j := 0; j < 7; j++ {
				edge := i == 0 || i == 6 || j == 0 || j == 6
				middle := i >= 2 && i <= 4 && j >= 2 && j <= 4
				want := edge || middle
				if got := m.At(r0+i, c0+j); got != want {
					t.Fatalf("finder at (%d,%d)+(row %d, col %d): %v, the standard says %v", r0, c0, i, j, got, want)
				}
			}
		}
	}
	// The timing patterns run along rows and columns 6, alternating
	// dark from the edge - another check the axes are not swapped.
	for i := 8; i < m.Size-8; i++ {
		want := i%2 == 0
		if m.At(6, i) != want {
			t.Errorf("horizontal timing at column %d: %v, want %v", i, m.At(6, i), want)
		}
		if m.At(i, 6) != want {
			t.Errorf("vertical timing at row %d: %v, want %v", i, m.At(i, 6), want)
		}
	}
}
