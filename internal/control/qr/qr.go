// Package qr draws QR codes with nothing outside the standard library,
// for the one code this project shows: a pairing URL. Byte mode, error
// correction level M, versions 1 to 10 (a URL up to 213 bytes). The bit
// placement, masks, format and version information and Reed-Solomon
// arithmetic follow ISO/IEC 18004; the tests prove every code this
// produces decodes back to its input with all syndromes zero, which is
// what a scanner checks before it trusts a symbol.
package qr

import (
	"errors"
	"strings"
)

// Matrix is a drawn symbol: Size by Size modules, On holds row-major
// modules.
type Matrix struct {
	Version int
	Size    int
	on      []bool
}

// At is the module at row and column: true means dark.
func (m *Matrix) At(row, col int) bool { return m.on[row*m.Size+col] }

// Rows is the symbol as one string per row: "1" for a dark module and
// "0" for a light one. The Control Center sends it to its own web page,
// which draws the code on a canvas - an <img> request carries no session
// header, so a PNG route the page could not authenticate to.
func (m *Matrix) Rows() []string {
	rows := make([]string, m.Size)
	for r := 0; r < m.Size; r++ {
		var b strings.Builder
		b.Grow(m.Size)
		for c := 0; c < m.Size; c++ {
			if m.At(r, c) {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		rows[r] = b.String()
	}
	return rows
}

func (m *Matrix) set(row, col int, v bool) {
	m.on[row*m.Size+col] = v
}

// group is n identical blocks with dataPerBlock data codewords each.
type group struct {
	n, dataPerBlock int
}

type versionSpec struct {
	ecPerBlock int
	groups     []group
}

func (v versionSpec) blocks() int {
	n := 0
	for _, g := range v.groups {
		n += g.n
	}
	return n
}

func (v versionSpec) dataWords() int {
	n := 0
	for _, g := range v.groups {
		n += g.n * g.dataPerBlock
	}
	return n
}

// versions holds error correction level M for versions 1 to 10
// (ISO/IEC 18004 Tables 13-22, the M column).
var versions = map[int]versionSpec{
	1:  {ecPerBlock: 10, groups: []group{{1, 16}}},
	2:  {ecPerBlock: 16, groups: []group{{1, 28}}},
	3:  {ecPerBlock: 26, groups: []group{{1, 44}}},
	4:  {ecPerBlock: 18, groups: []group{{2, 32}}},
	5:  {ecPerBlock: 24, groups: []group{{2, 43}}},
	6:  {ecPerBlock: 16, groups: []group{{4, 27}}},
	7:  {ecPerBlock: 18, groups: []group{{4, 31}}},
	8:  {ecPerBlock: 22, groups: []group{{2, 38}, {2, 39}}},
	9:  {ecPerBlock: 22, groups: []group{{3, 36}, {2, 37}}},
	10: {ecPerBlock: 26, groups: []group{{4, 43}, {1, 44}}},
}

// alignPositions are the alignment-pattern centres per version.
var alignPositions = map[int][]int{
	2: {6, 18}, 3: {6, 22}, 4: {6, 26}, 5: {6, 30}, 6: {6, 34},
	7: {6, 22, 38}, 8: {6, 24, 42}, 9: {6, 26, 46}, 10: {6, 28, 50},
}

// ErrTooLong is what Encode returns for input no version 1-10 can hold.
var ErrTooLong = errors.New("qr: too much data for versions 1-10 in byte mode")

// Encode draws data as a byte-mode QR code at level M, in the smallest
// version that fits.
func Encode(data []byte) (*Matrix, error) {
	ver := 0
	for v := 1; v <= 10; v++ {
		s := versions[v]
		header := 2 // 4 mode bits + 8 count bits rounded to codewords
		if v == 10 {
			header = 3 // the count field is 16 bits from version 10
		}
		if len(data) <= s.dataWords()-header {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, ErrTooLong
	}
	spec := versions[ver]
	cw := bitstream(ver, spec, data)
	blocks := split(cw, spec)
	for i := range blocks {
		blocks[i].ec = rsEncode(blocks[i].data, spec.ecPerBlock)
	}
	final := interleave(blocks, spec)
	return draw(ver, final)
}

// bitstream builds the data codewords: mode, count, payload, terminator,
// pad bytes.
func bitstream(ver int, spec versionSpec, data []byte) []byte {
	var bits []bool
	put := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, v&(1<<i) != 0)
		}
	}
	put(4, 4) // byte mode
	if ver == 10 {
		put(len(data), 16)
	} else {
		put(len(data), 8)
	}
	for _, b := range data {
		put(int(b), 8)
	}
	capBits := spec.dataWords() * 8
	for i := 0; i < 4 && len(bits) < capBits; i++ {
		bits = append(bits, false) // terminator
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	out := make([]byte, 0, spec.dataWords())
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			b <<= 1
			if bits[i+j] {
				b |= 1
			}
		}
		out = append(out, b)
	}
	for i := 0; len(out) < spec.dataWords(); i++ {
		if i%2 == 0 {
			out = append(out, 0xEC)
		} else {
			out = append(out, 0x11)
		}
	}
	return out
}

type block struct {
	data []byte
	ec   []byte
}

func split(data []byte, spec versionSpec) []block {
	var out []block
	off := 0
	for _, g := range spec.groups {
		for i := 0; i < g.n; i++ {
			out = append(out, block{data: data[off : off+g.dataPerBlock]})
			off += g.dataPerBlock
		}
	}
	return out
}

// interleave weaves the blocks the way the standard orders the final
// codeword sequence: data column by column, then error correction.
func interleave(blocks []block, spec versionSpec) []byte {
	var out []byte
	maxData := 0
	for _, b := range blocks {
		if len(b.data) > maxData {
			maxData = len(b.data)
		}
	}
	for i := 0; i < maxData; i++ {
		for _, b := range blocks {
			if i < len(b.data) {
				out = append(out, b.data[i])
			}
		}
	}
	for i := 0; i < spec.ecPerBlock; i++ {
		for _, b := range blocks {
			out = append(out, b.ec[i])
		}
	}
	return out
}

// --- Reed-Solomon over GF(256), primitive polynomial x^8+x^4+x^3+x^2+1.

var gfExp [512]byte
var gfLog [256]byte

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// rsGenerator is the generator polynomial of degree n, coefficients from
// x^n down to 1.
func rsGenerator(n int) []byte {
	g := []byte{1}
	for i := 0; i < n; i++ {
		next := make([]byte, len(g)+1)
		for j, c := range g {
			next[j] ^= c
			next[j+1] ^= gfMul(c, gfExp[i])
		}
		g = next
	}
	return g
}

func rsEncode(data []byte, n int) []byte {
	g := rsGenerator(n)
	rem := make([]byte, n)
	for _, d := range data {
		factor := d ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for i := 0; i < n; i++ {
			rem[i] ^= gfMul(g[i+1], factor)
		}
	}
	return rem
}

// syndrome evaluates the full codeword (data then ec) at alpha^0 to
// alpha^(n-1); zero means every check passed.
func syndrome(data, ec []byte) int {
	full := append(append([]byte(nil), data...), ec...)
	n := len(ec)
	var acc int
	for i := 0; i < n; i++ {
		val := byte(0)
		for _, c := range full {
			val = gfMul(val, gfExp[i]) ^ c
		}
		acc |= int(val)
	}
	return acc
}

// --- matrix construction

func functionMap(ver int) [][]bool {
	size := 4*ver + 17
	f := make([][]bool, size)
	for i := range f {
		f[i] = make([]bool, size)
	}
	// Finders with separators, and the timing patterns they share.
	for _, c := range [][2]int{{3, 3}, {3, size - 4}, {size - 4, 3}} {
		for dr := -4; dr <= 4; dr++ {
			for dc := -4; dc <= 4; dc++ {
				r, col := c[0]+dr, c[1]+dc
				if r < 0 || r >= size || col < 0 || col >= size {
					continue
				}
				// The separator ring belongs to the function
				// pattern too: data may never touch it, or the light
				// ring a scanner uses to find the finder disappears.
				if max(abs(dr), abs(dc)) <= 4 {
					f[r][col] = true
				}
			}
		}
	}
	for i := 0; i < size; i++ {
		f[6][i] = true
		f[i][6] = true
	}
	// Alignment patterns, except where a finder already covers them.
	for _, r := range alignPositions[ver] {
		for _, col := range alignPositions[ver] {
			if (r == 6 && col == 6) || (r == 6 && col == size-7) || (r == size-7 && col == 6) {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					f[r+dr][col+dc] = true
				}
			}
		}
	}
	// Format information areas and the dark module.
	for i := 0; i <= 8; i++ {
		f[8][i] = true
		f[i][8] = true
	}
	for i := 0; i < 8; i++ {
		f[8][size-1-i] = true
		f[size-1-i][8] = true
	}
	if ver >= 7 {
		for i := 0; i < 6; i++ {
			for j := 0; j < 3; j++ {
				f[i][size-11+j] = true
				f[size-11+j][i] = true
			}
		}
	}
	return f
}

func draw(ver int, codewords []byte) (*Matrix, error) {
	size := 4*ver + 17
	fn := functionMap(ver)
	m := &Matrix{Version: ver, Size: size, on: make([]bool, size*size)}
	m.drawFunctionPatterns()
	// Data, unmasked.
	bit := 0
	upward := true
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for i := 0; i < size; i++ {
			row := i
			if upward {
				row = size - 1 - i
			}
			for j := 0; j < 2; j++ {
				col := right - j
				if fn[row][col] {
					continue
				}
				var on bool
				if bit < len(codewords)*8 {
					on = codewords[bit/8]&(1<<(7-bit%8)) != 0
					bit++
				}
				m.set(row, col, on)
			}
		}
		upward = !upward
	}
	best, bestPenalty := 0, -1
	for mask := 0; mask < 8; mask++ {
		m.applyMask(mask, fn)
		m.drawFormatBits(mask)
		if ver >= 7 {
			m.drawVersionBits()
		}
		p := m.penalty()
		if bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
		m.applyMask(mask, fn) // undo: the mask is its own inverse
	}
	m.applyMask(best, fn)
	m.drawFormatBits(best)
	if ver >= 7 {
		m.drawVersionBits()
	}
	return m, nil
}

func (m *Matrix) drawFunctionPatterns() {
	size := m.Size
	// Timing first: the finder patterns then paint over the modules
	// where the two meet, exactly as the standard's pictures show.
	for i := 0; i < size; i++ {
		m.set(6, i, i%2 == 0)
		m.set(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {3, size - 4}, {size - 4, 3}} {
		for dr := -4; dr <= 4; dr++ {
			for dc := -4; dc <= 4; dc++ {
				r, col := c[0]+dr, c[1]+dc
				if r < 0 || r >= size || col < 0 || col >= size {
					continue
				}
				d := max(abs(dr), abs(dc))
				m.set(r, col, d != 2 && d <= 3)
			}
		}
	}
	for _, r := range alignPositions[m.Version] {
		for _, col := range alignPositions[m.Version] {
			if (r == 6 && col == 6) || (r == 6 && col == size-7) || (r == size-7 && col == 6) {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					m.set(r+dr, col+dc, max(abs(dr), abs(dc)) != 1)
				}
			}
		}
	}
	m.set(size-8, 8, true) // the dark module
}

func maskBit(mask, row, col int) bool {
	switch mask {
	case 0:
		return (row+col)%2 == 0
	case 1:
		return row%2 == 0
	case 2:
		return col%3 == 0
	case 3:
		return (row+col)%3 == 0
	case 4:
		return (row/2+col/3)%2 == 0
	case 5:
		return row*col%2+row*col%3 == 0
	case 6:
		return (row*col%2+row*col%3)%2 == 0
	case 7:
		return ((row+col)%2+row*col%3)%2 == 0
	}
	return false
}

func (m *Matrix) applyMask(mask int, fn [][]bool) {
	for r := 0; r < m.Size; r++ {
		for c := 0; c < m.Size; c++ {
			if !fn[r][c] && maskBit(mask, r, c) {
				m.set(r, c, !m.At(r, c))
			}
		}
	}
}

// formatBits is the 15-bit format information: level M (00), the mask,
// the BCH(15,5) check and the standard's XOR pattern.
func formatBits(mask int) int {
	data := mask // level M's two bits are zero
	bits := data << 10
	for i := 14; i >= 10; i-- {
		if bits&(1<<i) != 0 {
			bits ^= 0x537 << (i - 10)
		}
	}
	return ((data << 10) | bits) ^ 0x5412
}

func (m *Matrix) drawFormatBits(mask int) {
	v := formatBits(mask)
	setBit := func(row, col, i int) { m.set(row, col, v&(1<<i) != 0) }
	for i := 0; i <= 5; i++ {
		setBit(i, 8, i)
	}
	setBit(7, 8, 6)
	setBit(8, 8, 7)
	setBit(8, 7, 8)
	for i := 9; i <= 14; i++ {
		setBit(8, 14-i, i)
	}
	for i := 0; i <= 7; i++ {
		setBit(8, m.Size-1-i, i)
	}
	for i := 8; i <= 14; i++ {
		setBit(m.Size-15+i, 8, i)
	}
}

// versionBits is the 18-bit version information for versions 7-10.
func versionBits(ver int) int {
	bits := ver << 12
	for i := 17; i >= 12; i-- {
		if bits&(1<<i) != 0 {
			bits ^= 0x1F25 << (i - 12)
		}
	}
	return (ver << 12) | bits
}

func (m *Matrix) drawVersionBits() {
	v := versionBits(m.Version)
	for i := 0; i < 18; i++ {
		on := v&(1<<i) != 0
		row, col := i/3, m.Size-11+i%3
		m.set(row, col, on)
		m.set(col, row, on)
	}
}

func (m *Matrix) penalty() int {
	size := m.Size
	p := 0
	// Rule 1: runs of five or more, rows and columns.
	line := func(get func(i int) bool) {
		runLen, runVal := 0, false
		for i := 0; i < size; i++ {
			v := get(i)
			if v == runVal {
				runLen++
			} else {
				if runLen >= 5 {
					p += runLen - 2
				}
				runVal, runLen = v, 1
			}
		}
		if runLen >= 5 {
			p += runLen - 2
		}
	}
	for i := 0; i < size; i++ {
		row := i
		line(func(j int) bool { return m.At(row, j) })
		col := i
		line(func(j int) bool { return m.At(j, col) })
	}
	// Rule 2: 2x2 blocks of one colour.
	for r := 0; r < size-1; r++ {
		for c := 0; c < size-1; c++ {
			v := m.At(r, c)
			if m.At(r, c+1) == v && m.At(r+1, c) == v && m.At(r+1, c+1) == v {
				p += 3
			}
		}
	}
	// Rule 3: finder-like 1:1:3:1:1 with four light modules beside it.
	pat := []bool{true, false, true, true, true, false, true}
	for i := 0; i < size; i++ {
		for j := 0; j+11 <= size; j++ {
			for _, off := range []int{0, 4} {
				ok := true
				for k := 0; k < 7; k++ {
					if m.At(i, j+off+k) != pat[k] {
						ok = false
						break
					}
				}
				if ok {
					light := true
					for k := -4; k < 0; k++ {
						if j+off+k < 0 || j+off+k >= size || m.At(i, j+off+k) {
							light = false
						}
					}
					if light {
						p += 40
					}
					light = true
					for k := 7; k < 11; k++ {
						if j+off+k >= size || m.At(i, j+off+k) {
							light = false
						}
					}
					if light {
						p += 40
					}
				}
			}
			for _, off := range []int{0, 4} {
				ok := true
				for k := 0; k < 7; k++ {
					if m.At(j+off+k, i) != pat[k] {
						ok = false
						break
					}
				}
				if ok {
					light := true
					for k := -4; k < 0; k++ {
						if j+off+k < 0 || j+off+k >= size || m.At(j+off+k, i) {
							light = false
						}
					}
					if light {
						p += 40
					}
					light = true
					for k := 7; k < 11; k++ {
						if j+off+k >= size || m.At(j+off+k, i) {
							light = false
						}
					}
					if light {
						p += 40
					}
				}
			}
		}
	}
	// Rule 4: balance of dark and light modules.
	dark := 0
	for i := 0; i < size*size; i++ {
		if m.on[i] {
			dark++
		}
	}
	percent := dark * 100 / (size * size)
	prev, next := percent-percent%5, percent-percent%5+5
	k := min(abs(prev-50)/5, abs(next-50)/5)
	p += k * 10
	return p
}

// --- readers shared with the tests

// readFormatTopLeft reads the first copy of the format information and
// returns its 15 bits with the XOR pattern undone; -1 when the BCH check
// fails.
func readFormatTopLeft(m *Matrix) int {
	var v int
	get := func(row, col, i int) {
		if m.At(row, col) {
			v |= 1 << i
		}
	}
	for i := 0; i <= 5; i++ {
		get(i, 8, i)
	}
	get(7, 8, 6)
	get(8, 8, 7)
	get(8, 7, 8)
	for i := 9; i <= 14; i++ {
		get(8, 14-i, i)
	}
	return checkFormat(v)
}

func readFormatSplit(m *Matrix) int {
	var v int
	get := func(row, col, i int) {
		if m.At(row, col) {
			v |= 1 << i
		}
	}
	for i := 0; i <= 7; i++ {
		get(8, m.Size-1-i, i)
	}
	for i := 8; i <= 14; i++ {
		get(m.Size-15+i, 8, i)
	}
	return checkFormat(v)
}

func checkFormat(v int) int {
	raw := v ^ 0x5412
	bits := raw
	for i := 14; i >= 10; i-- {
		if bits&(1<<i) != 0 {
			bits ^= 0x537 << (i - 10)
		}
	}
	if bits != 0 {
		return -1
	}
	return raw
}

func readVersion(m *Matrix) int {
	var v int
	for i := 0; i < 18; i++ {
		if m.At(i/3, m.Size-11+i%3) {
			v |= 1 << i
		}
	}
	bits := v
	for i := 17; i >= 12; i-- {
		if bits&(1<<i) != 0 {
			bits ^= 0x1F25 << (i - 12)
		}
	}
	if bits != 0 {
		return -1
	}
	return v >> 12
}

// deinterleave rebuilds the blocks from the final codeword sequence.
func deinterleave(bits []byte, spec versionSpec) []block {
	nb := spec.blocks()
	totalData := spec.dataWords()
	blocks := make([]block, nb)
	sizes := make([]int, nb)
	i := 0
	for _, g := range spec.groups {
		for k := 0; k < g.n; k++ {
			sizes[i] = g.dataPerBlock
			i++
		}
	}
	maxData := 0
	for _, s := range sizes {
		if s > maxData {
			maxData = s
		}
	}
	for b := range blocks {
		blocks[b].data = make([]byte, sizes[b])
		blocks[b].ec = make([]byte, spec.ecPerBlock)
	}
	pos := 0
	for i := 0; i < maxData; i++ {
		for b := range blocks {
			if i < sizes[b] {
				blocks[b].data[i] = bits[pos]
				pos++
			}
		}
	}
	for i := 0; i < spec.ecPerBlock; i++ {
		for b := range blocks {
			blocks[b].ec[i] = bits[pos]
			pos++
		}
	}
	if pos != totalData+nb*spec.ecPerBlock {
		// The stream was shorter than the table: the caller's syndromes
		// will fail; return what we have.
		return blocks
	}
	return blocks
}

func joinBlocks(blocks []block) []byte {
	var out []byte
	for _, b := range blocks {
		out = append(out, b.data...)
	}
	return out
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
