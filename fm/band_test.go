package main

import (
	"strings"
	"testing"
)

func testView() *bandView {
	v := &bandView{scan: make([]float64, (bandHigh-bandLow)/bandSize), tuned: "94.5",
		names: stations{"94.5": {Auto: "KFMT"}, "88.1": {Name: "Jazz"}, "107.9": {Auto: "KEND"}, "101.1": {}, "95.3": {Auto: "KNEAR"}}}
	for f := range v.names {
		k := (khz(f) - bandLow) / bandSize
		v.scan[k-1], v.scan[k] = 30, 30
	}
	return v
}

func lines(c []cell, cols int) []string {
	var out []string
	for ; len(c) > 0; c = c[cols:] {
		var b strings.Builder
		for _, v := range c[:cols] {
			b.WriteRune(v.r)
		}
		out = append(out, b.String())
	}
	return out
}

func TestDrawBand(t *testing.T) {
	v := testView()
	out := v.draw(7, 101)
	l := lines(out, 101)
	t.Log("\n" + strings.Join(l, "\n"))
	for _, want := range []string{"KFMT 94.5", "Jazz", "KEND"} {
		if !strings.Contains(l[0], want) {
			t.Errorf("%q is not in %q", want, l[0])
		}
	}
	if strings.Contains(l[0], "KNEAR") {
		t.Error("the names overlap")
	}
	x := (94500 - bandLow) * 101 / (bandHigh - bandLow)
	if c := out[101+x]; c.r != '█' || c.color != colorTuned {
		t.Errorf("the current station has %q in color %d", c.r, c.color)
	}
	if c := out[101+(101100-bandLow)*101/(bandHigh-bandLow)]; c.color != colorStation || c.r != '█' {
		t.Errorf("101.1 has %q in color %d", c.r, c.color)
	}
	if !strings.Contains(l[6], "88") || !strings.Contains(l[6], "106") {
		t.Errorf("scale %q", l[6])
	}
	if out[2*101+50].r != ' ' {
		t.Error("the noise has a high bar")
	}
}

func TestDrawBandSizes(t *testing.T) {
	for _, v := range []*bandView{testView(), {}, {tuned: "162.4"}, {tuned: "107.9", live: band{First: 107750, Step: 50, Levels: make([]float64, 15)}}, {tuned: "87.5", live: band{First: 87350, Step: 50, Levels: make([]float64, 15)}}} {
		for rows := 1; rows < 40; rows += 3 {
			for cols := 1; cols < 500; cols += 13 {
				if got := len(v.draw(rows, cols)); got != rows*cols {
					t.Fatalf("%d x %d: %d cells", rows, cols, got)
				}
			}
		}
	}
}

func TestLiveLevelsReplaceScan(t *testing.T) {
	v := testView()
	v.live = band{First: 94350, Step: 50, Levels: []float64{7, 8, 9}}
	got := v.levels()
	k := (94350 - bandLow) / bandSize
	if got[k] != 7 || got[k+2] != 9 || got[k-1] != 0 {
		t.Error(got[k-1 : k+3])
	}
}
