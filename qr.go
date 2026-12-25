package main

import (
	"errors"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// qrSpec describes one QR code version at error correction level L.
type qrSpec struct {
	version          int
	size             int
	ecCW             int
	g1Blocks, g1Data int
	g2Blocks, g2Data int
	align            []int
}

// qrSpecs lists QR versions 1 to 10 at error correction level L.
var qrSpecs = []qrSpec{
	{version: 1, size: 21, ecCW: 7, g1Blocks: 1, g1Data: 19},
	{version: 2, size: 25, ecCW: 10, g1Blocks: 1, g1Data: 34, align: []int{6, 18}},
	{version: 3, size: 29, ecCW: 15, g1Blocks: 1, g1Data: 55, align: []int{6, 22}},
	{version: 4, size: 33, ecCW: 20, g1Blocks: 1, g1Data: 80, align: []int{6, 26}},
	{version: 5, size: 37, ecCW: 26, g1Blocks: 1, g1Data: 108, align: []int{6, 30}},
	{version: 6, size: 41, ecCW: 18, g1Blocks: 2, g1Data: 68, align: []int{6, 34}},
	{version: 7, size: 45, ecCW: 20, g1Blocks: 2, g1Data: 78, align: []int{6, 22, 38}},
	{version: 8, size: 49, ecCW: 24, g1Blocks: 2, g1Data: 97, align: []int{6, 24, 42}},
	{version: 9, size: 53, ecCW: 30, g1Blocks: 2, g1Data: 116, align: []int{6, 26, 46}},
	{version: 10, size: 57, ecCW: 18, g1Blocks: 2, g1Data: 68, g2Blocks: 2, g2Data: 69, align: []int{6, 28, 50}},
}

// dataCapacity is the number of data codewords for this version.
func (s qrSpec) dataCapacity() int { return s.g1Blocks*s.g1Data + s.g2Blocks*s.g2Data }

func (s qrSpec) blocks() int { return s.g1Blocks + s.g2Blocks }

// qrPickSpec returns the smallest version that fits n bytes.
func qrPickSpec(n int) (qrSpec, bool) {
	for _, s := range qrSpecs {
		headerBits := 4 + 8
		if s.version >= 10 {
			headerBits = 4 + 16
		}
		if s.dataCapacity()*8 >= headerBits+8*n {
			return s, true
		}
	}
	return qrSpec{}, false
}

// GF(256) tables for Reed-Solomon with polynomial 0x11D.
var (
	gfExp [512]byte
	gfLog [256]byte
)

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

// qrRS returns the error correction codewords for one data block.
func qrRS(data []byte, ecLen int) []byte {
	gen := []byte{1}
	for i := 0; i < ecLen; i++ {
		next := make([]byte, len(gen)+1)
		root := gfExp[i]
		for j, g := range gen {
			next[j] ^= g
			next[j+1] ^= gfMul(g, root)
		}
		gen = next
	}
	rem := make([]byte, ecLen)
	for _, d := range data {
		factor := d ^ rem[0]
		copy(rem, rem[1:])
		rem[ecLen-1] = 0
		for j := 0; j < ecLen; j++ {
			rem[j] ^= gfMul(gen[j+1], factor)
		}
	}
	return rem
}

// qrCodewords builds the final data + error correction codeword stream in
// byte mode, split into blocks and interleaved as the QR standard requires.
func qrCodewords(text string, s qrSpec) ([]byte, error) {
	data := []byte(text)
	var bits []bool
	addBits := func(val uint32, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (val>>uint(i))&1 == 1)
		}
	}
	addBits(4, 4) // byte mode indicator
	if s.version >= 10 {
		addBits(uint32(len(data)), 16)
	} else {
		addBits(uint32(len(data)), 8)
	}
	for _, b := range data {
		addBits(uint32(b), 8)
	}
	capacityBits := s.dataCapacity() * 8
	for i := 0; i < 4 && len(bits) < capacityBits; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	cw := make([]byte, 0, s.dataCapacity())
	for i := 0; i+8 <= len(bits); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			v <<= 1
			if bits[i+j] {
				v |= 1
			}
		}
		cw = append(cw, v)
	}
	pads := []byte{0xEC, 0x11}
	for i := 0; len(cw) < s.dataCapacity(); i++ {
		cw = append(cw, pads[i%2])
	}
	if len(cw) != s.dataCapacity() {
		return nil, errors.New("QR data does not fit")
	}

	type qrBlock struct{ data, ec []byte }
	blocks := make([]qrBlock, 0, s.blocks())
	pos := 0
	take := func(n int) []byte {
		out := append([]byte(nil), cw[pos:pos+n]...)
		pos += n
		return out
	}
	for i := 0; i < s.g1Blocks; i++ {
		d := take(s.g1Data)
		blocks = append(blocks, qrBlock{data: d, ec: qrRS(d, s.ecCW)})
	}
	for i := 0; i < s.g2Blocks; i++ {
		d := take(s.g2Data)
		blocks = append(blocks, qrBlock{data: d, ec: qrRS(d, s.ecCW)})
	}

	final := make([]byte, 0, len(cw)+s.ecCW*len(blocks))
	maxData := s.g1Data
	if s.g2Data > maxData {
		maxData = s.g2Data
	}
	for i := 0; i < maxData; i++ {
		for _, b := range blocks {
			if i < len(b.data) {
				final = append(final, b.data[i])
			}
		}
	}
	for i := 0; i < s.ecCW; i++ {
		for _, b := range blocks {
			final = append(final, b.ec[i])
		}
	}
	return final, nil
}

func newQRMatrix(n int) [][]bool {
	m := make([][]bool, n)
	for i := range m {
		m[i] = make([]bool, n)
	}
	return m
}

func copyQRMatrix(src [][]bool) [][]bool {
	dst := make([][]bool, len(src))
	for i := range src {
		dst[i] = append([]bool(nil), src[i]...)
	}
	return dst
}

// qrBaseMatrix draws all function patterns. The returned fn matrix marks the
// module positions that must not receive data bits.
func qrBaseMatrix(s qrSpec) (mod [][]bool, fn [][]bool) {
	size := s.size
	mod = newQRMatrix(size)
	fn = newQRMatrix(size)
	set := func(r, c int, dark bool) {
		if r < 0 || c < 0 || r >= size || c >= size {
			return
		}
		mod[r][c] = dark
		fn[r][c] = true
	}

	// Finder patterns and separators.
	drawFinder := func(r0, c0 int) {
		for r := -1; r <= 7; r++ {
			for c := -1; c <= 7; c++ {
				dark := false
				if r >= 0 && r <= 6 && c >= 0 && c <= 6 {
					if r == 0 || r == 6 || c == 0 || c == 6 {
						dark = true
					} else if r >= 2 && r <= 4 && c >= 2 && c <= 4 {
						dark = true
					}
				}
				set(r0+r, c0+c, dark)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, size-7)
	drawFinder(size-7, 0)

	// Timing patterns.
	for i := 8; i < size-8; i++ {
		dark := i%2 == 0
		set(6, i, dark)
		set(i, 6, dark)
	}

	// Alignment patterns.
	n := len(s.align)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue
			}
			cr, cc := s.align[i], s.align[j]
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					edge := max(qrAbs(dr), qrAbs(dc))
					set(cr+dr, cc+dc, edge != 1)
				}
			}
		}
	}

	// Dark module and format information reserved areas.
	set(4*s.version+9, 8, true)
	for i := 0; i <= 8; i++ {
		if i == 6 {
			continue
		}
		set(8, i, false)
		set(i, 8, false)
	}
	for i := size - 8; i < size; i++ {
		set(8, i, false)
		set(i, 8, false)
	}

	// Version information for version 7 and above.
	if s.version >= 7 {
		rem := uint32(s.version)
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := uint32(s.version)<<12 | rem
		for i := 0; i < 18; i++ {
			v := (bits>>uint(i))&1 == 1
			a := size - 11 + i%3
			b := i / 3
			set(b, a, v)
			set(a, b, v)
		}
	}
	return mod, fn
}

func qrMask(mask, r, c int) bool {
	switch mask {
	case 0:
		return (r+c)%2 == 0
	case 1:
		return r%2 == 0
	case 2:
		return c%3 == 0
	case 3:
		return (r+c)%3 == 0
	case 4:
		return (r/2+c/3)%2 == 0
	case 5:
		return (r*c)%2+(r*c)%3 == 0
	case 6:
		return ((r*c)%2+(r*c)%3)%2 == 0
	case 7:
		return ((r+c)%2+(r*c)%3)%2 == 0
	}
	return false
}

// qrPlaceData writes the codeword bits in the two-column zigzag pattern.
func qrPlaceData(m, fn [][]bool, s qrSpec, codewords []byte, mask int) {
	size := s.size
	totalBits := len(codewords) * 8
	bitAt := func(i int) bool {
		if i >= totalBits {
			return false
		}
		return (codewords[i/8]>>uint(7-i%8))&1 == 1
	}
	idx := 0
	dir := -1
	row := size - 1
	for col := size - 1; col >= 1; col -= 2 {
		if col == 6 {
			col--
		}
		for {
			for k := 0; k < 2; k++ {
				cc := col - k
				if !fn[row][cc] {
					bit := bitAt(idx)
					idx++
					if qrMask(mask, row, cc) {
						bit = !bit
					}
					m[row][cc] = bit
				}
			}
			row += dir
			if row < 0 || row >= size {
				row -= dir
				dir = -dir
				break
			}
		}
	}
}

// qrPlaceFormat writes the 15 format bits (level L + mask) in both copies.
func qrPlaceFormat(m [][]bool, s qrSpec, mask int) {
	size := s.size
	data := (0b01 << 3) | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := ((data << 10) | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>uint(i))&1 == 1 }

	for i := 0; i <= 5; i++ {
		m[i][8] = bit(i)
	}
	m[7][8] = bit(6)
	m[8][8] = bit(7)
	m[8][7] = bit(8)
	for i := 9; i < 15; i++ {
		m[8][14-i] = bit(i)
	}
	for i := 0; i < 8; i++ {
		m[8][size-1-i] = bit(i)
	}
	for i := 8; i < 15; i++ {
		m[size-15+i][8] = bit(i)
	}
	m[size-8][8] = true
}

func qrAt(m [][]bool, i, j int, row bool) bool {
	if row {
		return m[i][j]
	}
	return m[j][i]
}

// qrPenalty scores a masked matrix. Lower is better.
func qrPenalty(m [][]bool) int {
	size := len(m)
	score := 0

	// Rule 1: runs of 5 or more modules with the same color.
	for i := 0; i < size; i++ {
		for _, row := range []bool{true, false} {
			run := 1
			prev := qrAt(m, i, 0, row)
			for j := 1; j < size; j++ {
				cur := qrAt(m, i, j, row)
				if cur == prev {
					run++
				} else {
					if run >= 5 {
						score += run - 2
					}
					prev = cur
					run = 1
				}
			}
			if run >= 5 {
				score += run - 2
			}
		}
	}

	// Rule 2: 2x2 blocks with the same color.
	for r := 0; r < size-1; r++ {
		for c := 0; c < size-1; c++ {
			v := m[r][c]
			if m[r][c+1] == v && m[r+1][c] == v && m[r+1][c+1] == v {
				score += 3
			}
		}
	}

	// Rule 3: finder-like patterns in rows and columns.
	pat1 := []bool{true, false, true, true, true, false, true, false, false, false, false}
	pat2 := []bool{false, false, false, false, true, false, true, true, true, false, true}
	for i := 0; i < size; i++ {
		for _, row := range []bool{true, false} {
			for j := 0; j+11 <= size; j++ {
				m1, m2 := true, true
				for k := 0; k < 11; k++ {
					v := qrAt(m, i, j+k, row)
					if v != pat1[k] {
						m1 = false
					}
					if v != pat2[k] {
						m2 = false
					}
				}
				if m1 {
					score += 40
				}
				if m2 {
					score += 40
				}
			}
		}
	}

	// Rule 4: balance of dark and light modules.
	dark := 0
	for r := range m {
		for _, v := range m[r] {
			if v {
				dark++
			}
		}
	}
	pct := dark * 100 / (size * size)
	diff := pct - 50
	if diff < 0 {
		diff = -diff
	}
	score += (diff / 5) * 10
	return score
}

func qrAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// qrEncode makes a QR code for text in byte mode (error correction level L)
// and returns the module matrix. true means a dark module.
func qrEncode(text string) ([][]bool, error) {
	spec, ok := qrPickSpec(len(text))
	if !ok {
		return nil, errors.New("QR data is too long")
	}
	final, err := qrCodewords(text, spec)
	if err != nil {
		return nil, err
	}
	base, fn := qrBaseMatrix(spec)

	bestScore := -1
	var best [][]bool
	for mask := 0; mask < 8; mask++ {
		trial := copyQRMatrix(base)
		qrPlaceData(trial, fn, spec, final, mask)
		qrPlaceFormat(trial, spec, mask)
		score := qrPenalty(trial)
		if bestScore < 0 || score < bestScore {
			bestScore = score
			best = trial
		}
	}
	return best, nil
}

// renderQR draws the matrix with half-block characters (2 module rows per
// terminal line) with white light modules on a black background.
func renderQR(mod [][]bool) []string {
	const quiet = 4
	size := len(mod)
	total := size + quiet*2
	if total%2 != 0 {
		total++
	}
	isDark := func(r, c int) bool {
		rr, cc := r-quiet, c-quiet
		if rr < 0 || cc < 0 || rr >= size || cc >= size {
			return false
		}
		return mod[rr][cc]
	}
	cell := lipgloss.NewStyle().Foreground(lipgloss.Color("231")).Background(lipgloss.Color("16"))
	lines := make([]string, 0, (total+1)/2)
	for r := 0; r < total; r += 2 {
		var b strings.Builder
		for c := 0; c < total; c++ {
			top := isDark(r, c)
			bot := isDark(r+1, c)
			switch {
			case !top && !bot:
				b.WriteString("█")
			case !top && bot:
				b.WriteString("▀")
			case top && !bot:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		lines = append(lines, cell.Render(b.String()))
	}
	return lines
}

// wifiQRPayload builds the "WIFI:" text that phone cameras understand.
func wifiQRPayload(ssid, password, security string) string {
	sec := strings.ToLower(security)
	kind := "WPA"
	switch {
	case sec == "" || strings.Contains(sec, "open"):
		kind = "nopass"
	case strings.Contains(sec, "wep"):
		kind = "WEP"
	}
	esc := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			switch r {
			case '\\', ';', ',', ':', '"':
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		return b.String()
	}
	payload := "WIFI:T:" + kind + ";S:" + esc(ssid) + ";"
	if kind != "nopass" && password != "" {
		payload += "P:" + esc(password) + ";"
	}
	return payload + ";"
}
