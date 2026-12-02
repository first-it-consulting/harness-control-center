package qr

import (
	"bytes"
	"fmt"
	"testing"
)

// The encoder is used for exactly one thing: turning a pairing URL into a
// scannable code, byte mode, error correction level M. There is no
// reference library to compare against (no new dependencies), so the tests
// check the code against its own definition from both sides: the matrix is
// decoded back to the bytes it was made from, every error-correction block
// is proven by its Reed-Solomon syndromes being zero, and the fixed
// patterns are checked where the standard puts them.

func TestEncodeDecodeRoundTrip(t *testing.T) {
	inputs := []string{
		"x",
		"https://192.168.1.10:8443/pair?code=QFK4M7YD",
		"https://hcc.home.arpa:7443/pair?code=ZR2T6BQX",
		"https://10.8.0.5:7443/pair?code=" + string(bytes.Repeat([]byte("A"), 40)),
		"https://host:1/pair?code=" + string(bytes.Repeat([]byte("B"), 180)),
	}
	for _, in := range inputs {
		m, err := Encode([]byte(in))
		if err != nil {
			t.Errorf("Encode(%d bytes): %v", len(in), err)
			continue
		}
		if want := 4*m.Version + 17; m.Size != want {
			t.Errorf("size %d, want %d for version %d", m.Size, want, m.Version)
		}
		got, err := decodeForTest(m)
		if err != nil {
			t.Errorf("decode of the matrix for %q: %v", truncate(in), err)
			continue
		}
		if string(got) != in {
			t.Errorf("decoded %q, want %q", truncate(string(got)), truncate(in))
		}
	}
}

func TestEncodeTooLong(t *testing.T) {
	if _, err := Encode(bytes.Repeat([]byte("x"), 214)); err == nil {
		t.Error("214 bytes was accepted; versions 1-10 hold at most 213 in byte mode")
	}
}

func TestFixedPatterns(t *testing.T) {
	m, err := Encode([]byte("https://192.168.1.10:8443/pair?code=QFK4M7YD")) // version 4
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != 4 {
		t.Fatalf("version %d, want 4 for a 44-byte URL", m.Version)
	}
	// Finder patterns: the 7x7 squares at three corners, with their
	// separators, and none at the bottom-right.
	for _, c := range [][2]int{{0, 0}, {0, m.Size - 7}, {m.Size - 7, 0}} {
		for r := 0; r < 7; r++ {
			for col := 0; col < 7; col++ {
				edge := r == 0 || r == 6 || col == 0 || col == 6
				inner := r >= 2 && r <= 4 && col >= 2 && col <= 4
				want := edge || inner
				if m.At(c[0]+r, c[1]+col) != want {
					t.Errorf("finder at (%d,%d): module (%d,%d) = %v, want %v", c[0], c[1], r, col, m.At(c[0]+r, c[1]+col), want)
				}
			}
		}
	}
	// The bottom-right corner has no finder by construction: only three
	// corners are in the corner list, and the round-trip decode reads the
	// data there as data, which it would not if a pattern owned it.
	// Timing patterns on row 6 and column 6, starting dark.
	for i := 8; i < m.Size-8; i++ {
		want := i%2 == 0
		if m.At(6, i) != want || m.At(i, 6) != want {
			t.Errorf("timing at %d: row %v, col %v, want %v", i, m.At(6, i), m.At(i, 6), want)
		}
	}
	// The dark module beside the bottom-left format area.
	if !m.At(m.Size-8, 8) {
		t.Error("the dark module at (4*version+9, 8) is missing")
	}
	// Alignment pattern: version 4 has one centred at (26,26).
	if !m.At(26, 26) || !m.At(24, 24) || m.At(25, 25) {
		t.Error("the alignment pattern is not where version 4 puts it")
	}
}

func TestFormatInfoSurvivesBothCopies(t *testing.T) {
	for _, s := range []string{"short", "https://hcc.home.arpa:7443/pair?code=ZR2T6BQX"} {
		m, err := Encode([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		a := readFormatTopLeft(m)
		b := readFormatSplit(m)
		if a < 0 || b < 0 {
			t.Fatalf("format info does not decode: %d, %d", a, b)
		}
		if a != b {
			t.Errorf("the two copies of the format info differ: %015b vs %015b", a, b)
		}
		ec, mask := (a>>13)&3, (a>>10)&7
		if ec != 0 {
			t.Errorf("error correction bits %d, want 0 (level M is 00 in the format, by the standard's order)", ec)
		}
		if mask > 7 {
			t.Errorf("mask %d out of range", mask)
		}
	}
}

func TestVersionInfoForSevenPlus(t *testing.T) {
	// 110 bytes pushes past version 6 into the versions that carry the
	// version number itself.
	m, err := Encode(bytes.Repeat([]byte("z"), 110))
	if err != nil {
		t.Fatal(err)
	}
	if m.Version < 7 {
		t.Fatalf("version %d, want 7 or more", m.Version)
	}
	v := readVersion(m)
	if v != m.Version {
		t.Errorf("the version info reads %d, the matrix is version %d", v, m.Version)
	}
}

// encodeForTest helpers: decode the matrix back to its payload without
// using anything from the encoder's bit-stream path, so a wrong encoder
// and a wrong decoder do not cancel out: the decode walks the matrix the
// way a scanner does (read format, unmask, read codewords in the
// zigzag, split into blocks, check syndromes, de-interleave).

func decodeForTest(m *Matrix) ([]byte, error) {
	f := readFormatTopLeft(m)
	if f < 0 {
		return nil, fmt.Errorf("bad format info")
	}
	mask := (f >> 10) & 7
	spec, ok := versions[m.Version]
	if !ok {
		return nil, fmt.Errorf("no table for version %d", m.Version)
	}
	reserved := functionMap(m.Version)
	// Read the codeword bit stream.
	bits := make([]byte, 0, m.Size*m.Size/8)
	var cur byte
	nbits := 0
	upward := true
	for col := m.Size - 1; col > 0; col -= 2 {
		if col == 6 {
			col--
		}
		for i := 0; i < m.Size; i++ {
			row := i
			if upward {
				row = m.Size - 1 - i
			}
			for c := 0; c < 2; c++ {
				if reserved[row][col-c] {
					continue
				}
				on := m.At(row, col-c)
				if maskBit(mask, row, col-c) {
					on = !on
				}
				cur <<= 1
				if on {
					cur |= 1
				}
				nbits++
				if nbits == 8 {
					bits = append(bits, cur)
					cur, nbits = 0, 0
				}
			}
		}
		upward = !upward
	}
	// De-interleave into blocks and check each block's syndromes.
	blocks := deinterleave(bits, spec)
	for bi, b := range blocks {
		data, ec := b.data, b.ec
		if s := syndrome(data, ec); s != 0 {
			return nil, fmt.Errorf("block %d has a non-zero Reed-Solomon syndrome %#x", bi, s)
		}
	}
	all := joinBlocks(blocks)
	// Byte mode only: 4-bit mode 0100, then an 8-bit count for versions
	// 1-9 and a 16-bit one from version 10.
	getBits := func(off, n int) int {
		v := 0
		for i := 0; i < n; i++ {
			b := all[(off+i)/8]
			v = v<<1 | int(b>>(7-(off+i)%8))&1
		}
		return v
	}
	if len(all) < 2 {
		return nil, fmt.Errorf("too few codewords")
	}
	if getBits(0, 4) != 4 {
		return nil, fmt.Errorf("mode %d, want byte", getBits(0, 4))
	}
	countBits := 8
	if m.Version == 10 {
		countBits = 16
	}
	count := getBits(4, countBits)
	if (4+countBits+8*count+7)/8 > len(all) {
		return nil, fmt.Errorf("count %d beyond the codewords", count)
	}
	out := make([]byte, count)
	for i := 0; i < count; i++ {
		out[i] = byte(getBits(4+countBits+8*i, 8)) //nolint:gosec // eight bits by construction
	}
	return out, nil
}

func truncate(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}
