package main

import (
	"cmp"
	"math"
	"math/cmplx"
	"slices"
	"strings"
)

// rds decodes the data signal at 57 kHz: the station name and the song text.
// A station makes the data carrier and the bit clock from its 19 kHz pilot
// tone. The pilot is much stronger, so it gives the timing. Some stations do
// not lock the two: a search finds the small difference in frequency.
type rds struct {
	pilotOsc, dataOsc osc
	pilotLow, dataLow fir[complex64]
	matched           fir[complex64]
	pilot             complex128 // smooth pilot phase
	clock             float64    // time in bits, from the pilot
	energy            [rdsBins]float64
	offset            float64 // position of the decision in a bit
	bits              float64 // number of the last bit
	heard             int
	square            complex128 // mean of the squared symbols: gives the carrier phase
	phase             float64
	shift             float64 // difference between the data carrier and 3 x pilot, in Hz
	turn              float64 // phase from that difference
	part              complex128
	parts             int
	window            []complex128 // squared signal for the search

	blocks rdsBlocks
}

const (
	rdsRate = 24000.0 // sample rate after the filter
	rdsBins = 20

	rdsPart   = 20                         // samples in one value of the search window
	rdsWindow = int(2 * rdsRate / rdsPart) // 2 seconds
)

func newRDS() *rds {
	h := make([]float32, 20) // one bit is a full wave: a high half, then a low half
	for i := range h {
		h[i] = float32(math.Sin(2*math.Pi*(float64(i)+0.5)/20) / 10)
	}
	low := lowpass(2800, mpxRate, 241) // the same filter gives both signals the same delay
	return &rds{pilotLow: fir[complex64]{h: low, dec: 10}, dataLow: fir[complex64]{h: low, dec: 10},
		matched: fir[complex64]{h: h, dec: 1}, pilot: 1}
}

func (r *rds) run(mpx []float32) {
	p := make([]complex64, len(mpx))
	for i, v := range mpx {
		p[i] = complex(v, 0)
	}
	x := slices.Clone(p)
	r.pilotOsc.mix(p, -19000, mpxRate)
	r.dataOsc.mix(x, -57000, mpxRate)
	p, x = r.pilotLow.run(p, dotC), r.dataLow.run(x, dotC)
	steps := make([]float64, len(x))
	for i := range x {
		old := r.pilot
		r.pilot += 0.003 * (complex128(p[i]) - r.pilot)
		// The bit clock is the data carrier divided by 48.
		steps[i] = (1187.5+r.shift/48)/rdsRate + cmplx.Phase(r.pilot*cmplx.Conj(old))/(2*math.Pi*16)
		r.turn = math.Mod(r.turn+2*math.Pi*r.shift/rdsRate, 2*math.Pi)
		u := cmplx.Conj(r.pilot) / complex(cmplx.Abs(r.pilot)+1e-9, 0)
		x[i] *= complex64(u * u * u * cmplx.Rect(1, -r.turn))
	}
	// The filter keeps 19 samples of history: its first output is late.
	y := r.matched.run(x, dotC)
	steps = steps[len(steps)-len(y):]
	for i, v := range y {
		r.clock += steps[i]
		e := float64(real(v)*real(v) + imag(v)*imag(v))
		bin := int((r.clock - math.Floor(r.clock)) * rdsBins)
		r.energy[min(bin, rdsBins-1)] += e
		if n := math.Floor(r.clock - r.offset); n > r.bits {
			r.bits = n
			r.symbol(complex128(v))
		}
		r.part += complex128(v * v)
		if r.parts++; r.parts%rdsPart == 0 {
			r.window = append(r.window, r.part)
			r.part = 0
			if len(r.window) == rdsWindow {
				r.findCarrier()
				r.window = r.window[:0]
			}
		}
	}
}

// findCarrier measures the carrier error. The square of the signal has no
// data, only a tone at 2 times the error.
func (r *rds) findCarrier() {
	total := 0.0
	for _, v := range r.window {
		total += cmplx.Abs(v)
	}
	best, at := 0.0, 0.0
	for hz := -20.0; hz <= 20; hz += 0.1 {
		sum, w, rot := complex128(0), complex128(1), cmplx.Rect(1, -2*math.Pi*hz*rdsPart/rdsRate)
		for _, v := range r.window {
			sum += v * w
			w *= rot
		}
		if a := cmplx.Abs(sum); a > best {
			best, at = a, hz
		}
	}
	if best < 5*total/math.Sqrt(float64(rdsWindow)) {
		return // only noise
	}
	if math.Abs(at) < 0.5 {
		r.shift += at / 2 * 0.3
		return
	}
	r.shift += at / 2
	r.square, r.heard, r.energy = 0, 0, [rdsBins]float64{}
	r.blocks.score = [104]float64{}
}

func (r *rds) symbol(y complex128) {
	if r.heard++; r.heard%100 == 0 {
		r.adjustClock()
	}
	r.square += 0.001 * (y*y - r.square)
	d := cmplx.Phase(r.square)/2 - r.phase
	r.phase += d - math.Pi*math.Round(d/math.Pi) // do not turn by a half circle
	r.blocks.symbol(real(y * cmplx.Rect(1, -r.phase)))
}

// adjustClock moves the decision to the part of the bit with the most energy.
func (r *rds) adjustClock() {
	near := func(i int) float64 {
		return r.energy[i] + 0.5*(r.energy[(i+1)%rdsBins]+r.energy[(i+rdsBins-1)%rdsBins])
	}
	best := 0
	for i := range r.energy {
		if near(i) > near(best) {
			best = i
		}
	}
	d := float64(best)/rdsBins - r.offset
	d -= math.Round(d)
	if math.Abs(d) > 0.11 || r.heard < 1000 {
		r.offset += d
	}
	for i := range r.energy {
		r.energy[i] *= 0.98
	}
}

const (
	offsetA  = 0x0FC
	offsetB  = 0x198
	offsetC  = 0x168
	offsetC2 = 0x350
	offsetD  = 0x1B4
)

// rdsCheck returns the 10-bit remainder of a 26-bit block.
func rdsCheck(word uint32) uint32 {
	for i := 25; i >= 10; i-- {
		if word>>i&1 == 1 {
			word ^= 0x5B9 << (i - 10)
		}
	}
	return word & 0x3FF
}

type rdsBlock struct {
	data  uint16
	ok    bool
	exact bool // received without a correction
	soft  [26]float64
}

// rdsBlocks finds the 26-bit blocks in the symbols and joins 4 to a group.
type rdsBlocks struct {
	soft  [27]float64 // the last symbols; the newest is the last
	reg   uint32
	count int
	kinds map[uint16]float64 // how often each second block came, without its last 4 bits
	score [104]float64       // valid blocks for each possible start of a group
	start int                // the best start
	group [4]rdsBlock
	info  rdsInfo
	// onGroup is for tests.
	onGroup func([4]rdsBlock)
}

func blockIndex(rem uint32) int {
	switch rem {
	case offsetA:
		return 0
	case offsetB:
		return 1
	case offsetC, offsetC2:
		return 2
	case offsetD:
		return 3
	}
	return -1
}

// symbol takes one symbol. Its sign is the value and its size the confidence.
// A bit is a change of sign between two symbols.
func (b *rdsBlocks) symbol(v float64) {
	copy(b.soft[:], b.soft[1:])
	b.soft[26] = v
	b.reg = b.reg << 1 & 0x3FFFFFF
	if (v > 0) != (b.soft[25] > 0) {
		b.reg |= 1
	}
	b.count++
	if i := blockIndex(rdsCheck(b.reg)); i >= 0 {
		at := (b.count - 26*i - 26 + 208) % 104
		b.score[at]++
		if b.score[at] > b.score[b.start]*1.2 {
			b.start = at
		}
	}
	if b.count%104 == 0 {
		b.count = 0
		for k := range b.score {
			b.score[k] *= 0.98
		}
	}
	at := (b.count - b.start + 104) % 104
	if at%26 != 0 || b.score[b.start] < 2.5 {
		return
	}
	i := (at/26 + 3) % 4
	b.group[i] = b.decode(i)
	for k := range 26 { // a bit is as sure as the weaker of its two symbols
		x, y := b.soft[k], b.soft[k+1]
		b.group[i].soft[k] = min(math.Abs(x), math.Abs(y))
		if (x > 0) == (y > 0) {
			b.group[i].soft[k] *= -1
		}
	}
	if i == 1 {
		b.learnKind()
	}
	if i == 3 {
		b.info.group(b.group)
		if b.onGroup != nil {
			b.onGroup(b.group)
		}
		b.group = [4]rdsBlock{}
	}
}

// match returns how well the block agrees with a word, from -1 to 1.
func (d *rdsBlock) match(word uint32) float64 {
	sum, all := 0.0, 1e-9
	for k, v := range d.soft {
		all += math.Abs(v)
		if word>>(25-k)&1 == 0 {
			v = -v
		}
		sum += v
	}
	return sum / all
}

// learnKind improves the second block of a group. It has the group type and
// the address. A station uses only some types, so compare the signal with them.
func (b *rdsBlocks) learnKind() {
	d := &b.group[1]
	if b.kinds == nil {
		b.kinds = map[uint16]float64{}
	}
	if !d.exact {
		best, second, word := -1.0, -1.0, uint16(0)
		for kind, n := range b.kinds {
			if n < 2 {
				continue
			}
			for low := range uint16(16) {
				w := uint32(kind|low) << 10
				w |= rdsCheck(w) ^ offsetB
				if m := d.match(w); m > best {
					best, second, word = m, best, kind|low
				} else {
					second = max(second, m)
				}
			}
		}
		if best > 0.5 && best-second > 0.15 {
			d.data, d.ok, d.exact = word, true, true
		}
	}
	for kind := range b.kinds {
		if b.kinds[kind] *= 0.995; b.kinds[kind] < 0.05 {
			delete(b.kinds, kind)
		}
	}
	if d.ok {
		b.kinds[d.data&^15]++
	}
}

const rdsFlips = 7 // the number of doubtful symbols that decode can change

// decode returns block i. If the block has errors, it changes the symbols with
// the least confidence until the check is correct.
func (b *rdsBlocks) decode(index int) rdsBlock {
	valid := func(rem uint32) bool { return blockIndex(rem) == index }
	rem := rdsCheck(b.reg)
	if valid(rem) {
		return rdsBlock{data: uint16(b.reg >> 10), ok: true, exact: true}
	}
	var order [27]int
	total := 0.0
	for i := range order {
		order[i] = i
		total += math.Abs(b.soft[i])
	}
	slices.SortFunc(order[:], func(x, y int) int {
		return cmp.Compare(math.Abs(b.soft[x]), math.Abs(b.soft[y]))
	})
	best, second, found := math.Inf(1), math.Inf(1), uint32(0)
	for set := 1; set < 1<<rdsFlips; set++ {
		flip, cost := uint32(0), 0.0
		for k := range rdsFlips {
			if set>>k&1 == 1 {
				// A wrong symbol changes the bit before it and the bit after it.
				flip ^= uint32(3<<(26-order[k])>>1) & 0x3FFFFFF
				cost += math.Abs(b.soft[order[k]])
			}
		}
		if cost < second && valid(rem^rdsCheck(flip)) {
			if cost < best {
				best, second, found = cost, best, flip
			} else {
				second = cost
			}
		}
	}
	if mean := total / 27; best > 2*mean || second-best < 0.3*mean {
		return rdsBlock{}
	}
	return rdsBlock{data: uint16((b.reg ^ found) >> 10), ok: true}
}

// rdsInfo collects the station name and the radio text.
type rdsInfo struct {
	pi, piNext uint16
	name       string // a station name that does not change
	text       string // the last complete radio text

	ps      [4]uint16
	psCount [4]int // how often each part repeated

	// RT+ tags mark the title and the artist in the text.
	plusType uint16 // the group type that has the tags; 0 if there is none
	tagsLast [3]uint16
	title    string
	artist   string

	rt     [32]textPart // 2 characters each
	rtFlag uint16
}

// textPart adds the signals of a text block that repeats. The noise is
// different each time, so the sum is much clearer than 1 block.
type textPart struct {
	sum  [26]float64
	n    int
	last uint16
	have bool
	sure bool
}

// add returns false if the block has a different text.
func (p *textPart) add(d rdsBlock, offsets ...uint32) bool {
	var word uint32
	for k, v := range p.sum {
		if v > 0 {
			word |= 1 << (25 - k)
		}
	}
	if p.n >= 2 && d.match(word) < 0.3 {
		return false
	}
	word = 0
	for k, v := range d.soft {
		p.sum[k] += v
		if p.sum[k] > 0 {
			word |= 1 << (25 - k)
		}
	}
	p.n++
	if slices.Contains(offsets, rdsCheck(word)) {
		data := uint16(word >> 10)
		p.sure = p.have && p.last == data || d.exact && d.data == data && d.confident()
		p.last, p.have = data, true
	}
	return true
}

// confident reports whether no bit of the block is near the limit.
func (d *rdsBlock) confident() bool {
	low, all := math.Inf(1), 0.0
	for _, v := range d.soft {
		low, all = min(low, math.Abs(v)), all+math.Abs(v)
	}
	return low > 0.25*all/26
}

func (n *rdsInfo) group(g [4]rdsBlock) {
	if g[0].exact {
		if g[0].data == n.piNext {
			n.pi = g[0].data
		}
		n.piNext = g[0].data
	}
	if !g[1].ok {
		return
	}
	b := g[1].data
	switch b >> 11 {
	case 0, 1: // 0A and 0B: station name, 2 characters in each group
		if g[3].ok {
			n.putName(int(b&3), g[3], g[1].exact)
		}
	case 4: // 2A: radio text, 4 characters
		if g[1].exact {
			n.putText(b, int(b&15)*2, g[2:])
		}
	case 5: // 2B: radio text, 2 characters
		if g[1].exact {
			n.putText(b, int(b&15), g[3:])
		}
	case 6: // 3A: the station tells which group type has the RT+ tags
		if g[1].exact && g[3].exact && g[3].data == 0x4BD7 {
			n.plusType = b & 31
		}
	default:
		if n.plusType != 0 && b>>11 == n.plusType && g[1].exact && g[2].ok && g[3].ok {
			n.putTags([3]uint16{b & 31, g[2].data, g[3].data}, g[2].exact && g[3].exact)
		}
	}
}

// putTags cuts the title and the artist from the text.
func (n *rdsInfo) putTags(t [3]uint16, exact bool) {
	repeated := t == n.tagsLast
	n.tagsLast = t
	if !exact && !repeated {
		return
	}
	text := []rune(n.text)
	title, artist := "", ""
	cut := func(kind, start, size uint16) {
		if end := int(start + size + 1); end <= len(text) {
			switch s := strings.TrimSpace(string(text[start:end])); kind {
			case 1:
				title = s
			case 4:
				artist = s
			}
		}
	}
	cut(t[0]&7<<3|t[1]>>13, t[1]>>7&63, t[1]>>1&63)
	cut(t[1]&1<<5|t[2]>>11, t[2]>>5&63, t[2]&31)
	if title != "" && artist != "" {
		n.title, n.artist = title, artist
	}
}

// song returns the text for the player, which expects "artist - title".
func (n *rdsInfo) song(swap bool) string {
	if n.title != "" {
		return n.artist + " - " + n.title
	}
	if i := strings.LastIndex(n.text, " - "); swap && i > 0 {
		return n.text[i+3:] + " - " + n.text[:i]
	}
	return n.text
}

// putName collects the 8 characters of the station name. Some stations scroll
// text there, so only a text that stays the same is a name.
func (n *rdsInfo) putName(i int, d rdsBlock, exact bool) {
	if n.psCount[i] > 0 && n.ps[i] == d.data {
		n.psCount[i] = min(n.psCount[i]+1, 12)
	} else if n.psCount[i]--; n.psCount[i] < 0 || exact && d.exact {
		n.ps[i], n.psCount[i], n.name = d.data, 1, ""
	}
	if slices.Min(n.psCount[:]) >= 8 {
		var b []byte
		for _, v := range n.ps {
			b = append(b, byte(v>>8), byte(v))
		}
		n.name = rdsText(b)
	}
}

// putText adds text blocks. at is the index of the first 2 characters.
func (n *rdsInfo) putText(b uint16, at int, blocks []rdsBlock) {
	if flag := b & 16; flag != n.rtFlag { // a new text starts
		n.rtFlag, n.rt = flag, [32]textPart{}
	}
	for i, d := range blocks {
		offset := uint32(offsetD)
		if len(blocks) == 2 && i == 0 {
			offset = offsetC
		}
		if !n.rt[at+i].add(d, offset) { // a new text without a new flag
			n.rt = [32]textPart{}
			n.rt[at+i].add(d, offset)
		}
	}
	var text []byte
	for _, p := range n.rt {
		if !p.sure {
			return
		}
		text = append(text, byte(p.last>>8), byte(p.last))
		if i := slices.Index(text, '\r'); i >= 0 {
			text = text[:i]
			break
		}
	}
	if s := rdsText(text); s != n.text {
		n.text, n.title, n.artist = s, "", ""
	}
}

// station returns the best station name.
func (n *rdsInfo) station() string {
	if n.name != "" {
		return n.name
	}
	return callSign(n.pi)
}

// callSign converts the station code to the call letters of a US station.
func callSign(pi uint16) string {
	first := "K"
	v := int(pi) - 4096
	if v >= 17576 {
		first, v = "W", v-17576
	}
	if v < 0 || v >= 17576 {
		return ""
	}
	return first + string([]byte{byte('A' + v/676), byte('A' + v/26%26), byte('A' + v%26)})
}

const (
	rdsHigh80 = "áàéèíìóòúùÑÇŞß¡Ĳâäêëîïôöûüñçşğıĳ"
	rdsHighC0 = "ÁÀÉÈÍÌÓÒÚÙŘČŠŽĐĿÂÄÊËÎÏÔÖÛÜřčšžđŀ"
)

var rdsTable = func() (t [256]rune) {
	for i := ' '; i < 127; i++ {
		t[i] = i
	}
	for i, c := range []rune(rdsHigh80) {
		t[0x80+i] = c
	}
	for i, c := range []rune(rdsHighC0) {
		t[0xC0+i] = c
	}
	return t
}()

func rdsText(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		if r := rdsTable[c]; r != 0 {
			s.WriteRune(r)
		} else {
			s.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(s.String()), " ")
}
