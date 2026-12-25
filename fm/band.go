package main

import (
	"math"
	"slices"
)

const (
	bandLow  = 87800 // kHz
	bandHigh = 108000
	bandSize = 50 // kHz for one level

	colorEmpty   = 8  // gray
	colorStation = 10 // green
	colorTuned   = 11 // yellow
	colorText    = 7
)

// band has levels in dB, one for each Step from First, in kHz.
type band struct {
	First, Step int
	Levels      []float64
}

// bandView is the state of the FM band display.
type bandView struct {
	scan  []float64 // levels of the last scan, or nil
	live  band      // around the station that plays
	tuned string
	names stations
	shown []float64 // from 0 to 1, for smooth changes
}

type cell struct {
	r     rune
	color byte
}

// levels joins the last scan and the live values. A step without data is NaN.
func (v *bandView) levels() []float64 {
	out := make([]float64, (bandHigh-bandLow)/bandSize)
	for i := range out {
		out[i] = math.NaN()
	}
	copy(out, v.scan)
	if v.live.Step == bandSize {
		for i, db := range v.live.Levels {
			if k := (v.live.First-bandLow)/bandSize + i; k >= 0 && k < len(out) {
				out[k] = db
			}
		}
	}
	return out
}

// heights changes the levels to values from 0 to 1. The noise is near 0.
func heights(db []float64) []float64 {
	var known []float64
	for _, v := range db {
		if !math.IsNaN(v) {
			known = append(known, v)
		}
	}
	out := make([]float64, len(db))
	if len(known) == 0 {
		return out
	}
	slices.Sort(known)
	floor := known[len(known)/10]
	top := max(floor+25, known[len(known)-1])
	for i, v := range db {
		if !math.IsNaN(v) {
			out[i] = max(0.02, min(1, (v-floor)/(top-floor)))
		}
	}
	return out
}

// next moves the bars toward the new levels: up fast and down slowly.
func (v *bandView) next() []float64 {
	want := heights(v.levels())
	if len(v.shown) != len(want) {
		v.shown = want
		return want
	}
	for i, h := range want {
		speed := 0.25
		if h > v.shown[i] {
			speed = 0.6
		}
		v.shown[i] += speed * (h - v.shown[i])
	}
	return v.shown
}

// draw returns the cells in row order: names, bars and a frequency scale.
func (v *bandView) draw(rows, cols int) []cell {
	out := make([]cell, rows*cols)
	for i := range out {
		out[i] = cell{' ', colorText}
	}
	names, scale := 0, 0
	if rows >= 4 {
		names, scale = 1, 1
	}
	if rows >= 12 {
		names = 3
	}
	bars := rows - names - scale
	column := func(khz int) int { return (khz - bandLow) * cols / (bandHigh - bandLow) }

	color := make([]byte, cols)
	for i := range color {
		color[i] = colorEmpty
	}
	paint := func(freq string, c byte) {
		k := khz(freq)
		if k < bandLow || k >= bandHigh {
			return
		}
		for x := max(0, column(k-75)); x <= min(cols-1, column(k+75)); x++ {
			color[x] = c
		}
	}
	for f := range v.names {
		paint(f, colorStation)
	}
	paint(v.tuned, colorTuned)

	shown := v.next()
	for x := range cols {
		from := x * len(shown) / cols
		to := max(from+1, (x+1)*len(shown)/cols)
		h := int(math.Round(slices.Max(shown[from:to]) * float64(8*bars)))
		for y := range bars {
			if n := h - 8*(bars-1-y); n > 0 {
				out[(names+y)*cols+x] = cell{[]rune("▁▂▃▄▅▆▇█")[min(n, 8)-1], color[x]}
			}
		}
	}
	if names > 0 {
		v.label(out[:names*cols], names, cols, column)
	}
	if scale > 0 {
		row := out[(rows-1)*cols:]
		step := 2
		if cols < 50 {
			step = 5
		}
		for mhz := 88; mhz <= 108; mhz++ {
			if (mhz-90)%step == 0 {
				write(row, column(mhz*1000)-1, itoa(mhz), colorText)
			}
		}
	}
	return out
}

func itoa(n int) string { return mhz(n * 1000) }

// write puts a text in a row if it fits and does not touch other text.
func write(row []cell, at int, text string, color byte) bool {
	r := []rune(text)
	at = max(0, min(len(row)-len(r), at))
	if len(r) > len(row) {
		return false
	}
	for x := max(0, at-1); x < min(len(row), at+len(r)+1); x++ {
		if row[x].r != ' ' {
			return false
		}
	}
	for i, c := range r {
		row[at+i] = cell{c, color}
	}
	return true
}

// label writes the names above the stations. The current one is first, then
// the strong ones. A name without space is left out.
func (v *bandView) label(out []cell, rows, cols int, column func(int) int) {
	put := func(freq, text string, color byte) {
		at := column(khz(freq)) - len([]rune(text))/2
		for y := rows - 1; y >= 0; y-- {
			if write(out[y*cols:(y+1)*cols], at, text, color) {
				return
			}
		}
	}
	if k := khz(v.tuned); k >= bandLow && k < bandHigh {
		put(v.tuned, printable(v.names[v.tuned].label(), v.tuned), colorTuned)
	}
	height := func(f string) float64 {
		i := (khz(f) - bandLow) / bandSize
		if i < 0 || i >= len(v.shown) {
			return 0
		}
		return v.shown[i]
	}
	var list []string
	for f, st := range v.names {
		if f != v.tuned && st.label() != "" && isFM(f, st) {
			list = append(list, f)
		}
	}
	slices.SortFunc(list, func(a, b string) int {
		if d := height(b) - height(a); d != 0 {
			return int(math.Copysign(1, d))
		}
		return khz(a) - khz(b)
	})
	for _, f := range list {
		put(f, printable(v.names[f].label(), ""), colorStation)
	}
	if v.scan == nil {
		write(out[:cols], 0, "Select Scan for stations to see the complete band", colorText)
	}
}

// printable makes a short label. Wide or special characters would move the
// cells of the row.
func printable(name, freq string) string {
	var r []rune
	for _, c := range name {
		if c >= ' ' && c < 0x7f || c >= 0xa1 && c < 0x250 {
			r = append(r, c)
		}
	}
	if len(r) > 12 {
		r = r[:12]
	}
	if freq != "" && len(r) > 0 {
		return string(r) + " " + freq
	}
	return string(r) + freq
}
