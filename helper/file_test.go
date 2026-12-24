package main

import (
	"io"
	"os"
	"testing"
)

// TestRecording decodes a recording from rtl_sdr: set CLIAMP_FM_IQ to a file
// that was made 240 kHz above the station at 960000 samples per second.
func TestRecording(t *testing.T) {
	path := os.Getenv("CLIAMP_FM_IQ")
	if path == "" {
		t.Skip("CLIAMP_FM_IQ is not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, d := newReceiver(false), newRDS()
	types, blocks, exact, fixed := map[uint16]int{}, 0, 0, 0
	d.blocks.onGroup = func(g [4]rdsBlock) {
		for _, b := range g {
			blocks++
			if b.exact {
				exact++
			} else if b.ok {
				fixed++
			}
		}
		if g[1].exact {
			types[g[1].data>>11]++
			if g[1].data>>11 == d.blocks.info.plusType && d.blocks.info.plusType > 0 {
				b, c, e := g[1].data, g[2].data, g[3].data
				t.Logf("tags: %d @%d+%d, %d @%d+%d ok %v %v", b&7<<3|c>>13, c>>7&63, c>>1&63, c&1<<5|e>>11, e>>5&63, e&31, g[2].ok, g[3].ok)
			}
		}
	}
	buf := make([]byte, 96000)
	last := ""
	for i := 0; ; i++ {
		if _, err := io.ReadFull(f, buf); err != nil {
			break
		}
		_, mpx := r.process(buf)
		if i == 20 {
			noise, pilot := noiseAndPilot(mpx)
			t.Logf("noise %.0f, pilot %.0f", noise, pilot)
		}
		d.run(mpx)
		if n := d.blocks.info; n.name+n.song(false) != last {
			last = n.name + n.song(false)
			t.Logf("%.1f s: name %q, song %q", float64(i)/20, n.name, n.song(false))
		}
	}
	n := d.blocks.info
	part := ""
	for _, p := range n.rt {
		if p.have {
			part += rdsTextRaw(byte(p.last>>8), byte(p.last))
		} else {
			part += "__"
		}
	}
	t.Logf("text parts %q, kinds %x", part, d.blocks.kinds)
	t.Logf("call sign %q, PS %x %v, shift %.2f Hz, RT+ type %d, blocks %d, exact %d, corrected %d, group types (type*2+version) %v", callSign(n.pi), n.ps, n.psCount, d.shift, n.plusType, blocks, exact, fixed, types)
}

func rdsTextRaw(b ...byte) string {
	out := ""
	for _, c := range b {
		if r := rdsTable[c]; r != 0 {
			out += string(r)
		} else {
			out += "|"
		}
	}
	return out
}
