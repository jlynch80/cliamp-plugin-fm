package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// sameBurst returns the tone of one burst, from -1 to 1.
func sameBurst(text string) []float64 {
	data := append([]byte(strings.Repeat("\xab", 16)), text...)
	var out []float64
	phase, n := 0.0, 0
	for i := range 8 * len(data) {
		hz := 3 * sameBaud
		if data[i/8]>>(i%8)&1 == 1 {
			hz = 4 * sameBaud
		}
		for ; float64(n) < float64(i+1)*sameRate/sameBaud; n++ {
			phase += 2 * math.Pi * hz / sameRate
			out = append(out, math.Sin(phase))
		}
	}
	return out
}

func quietFor(seconds float64) []float64 { return make([]float64, int(seconds*sameRate)) }

// sameMessage has a header, a tone, a voice and the end mark.
func sameMessage(header string) []float64 {
	var out []float64
	add := func(text string) {
		for range 3 {
			out = append(append(out, sameBurst(text)...), quietFor(1)...)
		}
	}
	add(header)
	for i := range 2 * sameRate {
		out = append(out, math.Sin(2*math.Pi*1050*float64(i)/sameRate))
	}
	for i := range 3 * sameRate {
		t := float64(i) / sameRate
		out = append(out, 0.5*math.Sin(2*math.Pi*150*t)*(1+math.Sin(2*math.Pi*3*t))+0.3*math.Sin(2*math.Pi*1800*t)*math.Sin(2*math.Pi*4*t))
	}
	add("NNNN")
	return append(out, quietFor(3)...)
}

func decodeSAME(x []float64, noise float64, seed uint64) (headers []string, ends int) {
	rng := rand.New(rand.NewPCG(seed, 1))
	d := newSAME(func(h string) { headers = append(headers, h) }, func() { ends++ })
	for len(x) > 0 {
		n := min(1200, len(x))
		b := make([]float32, n)
		for i := range b {
			b[i] = float32(4000*(x[i]+noise*rng.NormFloat64()) + 300)
		}
		d.run(b)
		x = x[n:]
	}
	return headers, ends
}

const testHeader = "ZCZC-WXR-TOR-040109-040027-140017+0045-3581730-KTST/NWS-"

func TestSAME(t *testing.T) {
	x := append(quietFor(0.3), sameMessage(testHeader)...)
	for _, tt := range []struct{ noise, least float64 }{{0, 1}, {0.7, 1}, {1, 1}, {1.3, 0.5}, {1.6, 0}} {
		right, wrong, ended := 0, 0, 0
		const runs = 20
		for i := range runs {
			got, ends := decodeSAME(x, tt.noise, uint64(i))
			for _, h := range got {
				if h == testHeader {
					right++
				} else {
					wrong++
					t.Logf("wrong: %q", h)
				}
			}
			if ends > 0 {
				ended++
			}
		}
		t.Logf("noise %.1f: %d of %d headers, %d wrong, %d ends", tt.noise, right, runs, wrong, ended)
		if float64(right) < tt.least*runs || right > runs || wrong > 0 && tt.noise <= 1 || float64(ended) < tt.least*runs {
			t.Error("not sufficient")
		}
	}
}

func TestSAMEBrokenBursts(t *testing.T) {
	h := testHeader
	bad := func(i int, c byte) string { return h[:i] + string(c) + h[i+1:] }
	var x []float64
	for _, text := range []string{bad(10, '?'), bad(24, 'x'), bad(40, '#')} {
		x = append(append(x, sameBurst(text)...), quietFor(1)...)
	}
	if got, _ := decodeSAME(append(x, quietFor(3)...), 0.2, 1); len(got) != 1 || got[0] != h {
		t.Errorf("%q", got)
	}
}

func TestSAMENoFalseAlerts(t *testing.T) {
	x := make([]float64, 600*sameRate)
	for i := range x {
		s := float64(i) / sameRate
		x[i] = math.Sin(2*math.Pi*(1700*s+300*math.Sin(2*math.Pi*2*s))) * math.Sin(2*math.Pi*3*s)
	}
	for _, noise := range []float64{0.1, 5} {
		if got, ends := decodeSAME(x, noise, 3); got != nil || ends > 0 {
			t.Errorf("noise %.1f: %q, %d ends", noise, got, ends)
		}
	}
}

func TestParseAlert(t *testing.T) {
	now := time.Date(2026, 12, 24, 17, 32, 0, 0, time.UTC) // day 358
	a, ok := parseAlert(testHeader, now)
	if got := fmt.Sprint(ok, a.Name, a.Level, a.Areas, a.Sent.Format("01-02 15:04"), a.Until.Sub(a.Sent), a.Station); got !=
		"true Tornado warning warning [040109 040027 140017] 12-24 17:30 45m0s KTST/NWS" && got != "trueTornado warningwarning[040109 040027 140017]12-24 17:3045m0sKTST/NWS" {
		t.Error(got)
	}
	// A message from December that comes in January.
	a, _ = parseAlert(strings.Replace(testHeader, "3581730", "3652350", 1), time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC))
	if a.Sent.Format(time.DateTime) != "2026-12-31 23:50:00" {
		t.Error(a.Sent)
	}
	for code, want := range map[string]string{"TOA": levelWatch, "RWT": levelTest, "SVS": levelStatement, "FFW": levelWarning, "XYW": levelWarning, "XYS": levelStatement, "CAE": levelWarning, "NIC": levelTest} {
		if name, got := eventName(code); got != want || name == "" {
			t.Errorf("%s: %s %s", code, name, got)
		}
	}
	if _, ok := parseAlert(strings.Replace(testHeader, "3581730", "3582930", 1), now); ok {
		t.Error("hour 29 is accepted")
	}
}

// weatherIQ makes adapter samples of a weather station with an alert.
func weatherIQ(x []float64, amp float64, seed uint64) []byte {
	rng := rand.New(rand.NewPCG(seed, 9))
	noise := make([]float64, 1<<16)
	for i := range noise {
		noise[i] = 12 * rng.NormFloat64()
	}
	out := make([]byte, 0, 2*len(x)*iqRate/sameRate)
	phase := 0.0
	for _, v := range x {
		for range iqRate / sameRate {
			phase = math.Mod(phase+2*math.Pi*(-tuneAbove-2500+4000*v)/iqRate, 2*math.Pi)
			sin, cos := math.Sincos(phase)
			k := rng.Uint32()
			out = append(out, byte(max(0, min(255, amp*cos+noise[k&0xffff]+127.5))), byte(max(0, min(255, amp*sin+noise[k>>16]+127.5))))
		}
	}
	return out
}

// The decoder needs a signal of approximately 3.4 dB, which is amplitude 3.2.
func TestWeakAlert(t *testing.T) {
	x := append(append(quietFor(1.5), sameMessage(testHeader)[:10*sameRate]...), quietFor(1)...)
	for _, amp := range []float64{3.2, 4} {
		t.Run(fmt.Sprint(amp), func(t *testing.T) {
			t.Parallel()
			const runs = 4
			right, wrong, db := 0, 0, 0.0
			for seed := range uint64(runs) {
				iq := weatherIQ(x, amp, seed)
				r := newReceiver(true)
				d := newSAME(func(h string) {
					if h == testHeader {
						right++
					} else {
						wrong++
					}
				}, func() {})
				for len(iq) >= iqRate/10 {
					_, mpx := r.process(iq[:iqRate/10])
					d.run(mpx)
					iq = iq[iqRate/10:]
				}
				db += r.signal.db() / runs
			}
			t.Logf("signal %.1f dB: %d of %d, %d wrong", db, right, runs, wrong)
			if right < runs-1 || wrong > 0 {
				t.Error("not sufficient")
			}
		})
	}
}
