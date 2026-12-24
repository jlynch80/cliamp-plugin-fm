package main

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"testing"
)

// testMusic returns a random sound with the given RMS deviation in Hz.
func testMusic(rng *rand.Rand, n int, loud func(second float64) float64) []float32 {
	x := make([]float32, n+600)
	for i := range x {
		x[i] = float32(rng.NormFloat64())
	}
	f := fir[float32]{h: lowpass(5000, mpxRate, 601), dec: 1}
	x = f.run(x, dotR)
	for i := range x { // the filter keeps 5000/120000 of the power
		v := float64(x[i]) * math.Sqrt(24) * loud(float64(i)/mpxRate)
		x[i] = float32(max(-68000, min(68000, v)))
	}
	return x[:n]
}

// testIQ makes adapter samples of a stereo station that is off by 2 kHz.
func testIQ(music []float32, amp, noise float64) []byte {
	rng := rand.New(rand.NewPCG(7, 8))
	out, phase := make([]byte, 0, 8*len(music)), 0.0
	for i, v := range music {
		m := float64(v) + 6750*math.Sin(2*math.Pi*19000*float64(i)/mpxRate) + 2000 - tuneAbove
		for range iqRate / mpxRate {
			phase = math.Mod(phase+2*math.Pi*m/iqRate, 2*math.Pi)
			s, c := math.Sincos(phase)
			for _, p := range []float64{c, s} {
				out = append(out, byte(math.Round(max(0, min(255, amp*p+noise*rng.NormFloat64()+127.5)))))
			}
		}
	}
	return out
}

// testAudio returns the left channel. filter is false for the wide channel only.
func testAudio(iq []byte, filter bool) (audio []float64, db float64) {
	r := newReceiver(false)
	r.mode, r.weak.off = stereoOff, !filter
	for ; len(iq) >= 96000; iq = iq[96000:] {
		pcm, _ := r.process(iq[:96000])
		for i := 0; i+3 < len(pcm); i += 4 {
			audio = append(audio, float64(int16(binary.LittleEndian.Uint16(pcm[i:]))))
		}
	}
	return audio, r.signal.db()
}

func TestWeakStation(t *testing.T) {
	steady := func(v float64) func(float64) float64 { return func(float64) float64 { return v } }
	for _, tt := range []struct {
		name       string
		loud       func(float64) float64
		amp, noise float64
		gain       float64 // minimum improvement in dB
	}{
		{"quiet, very weak", steady(11000), 22, 24, 4},
		{"loud, very weak", steady(25000), 22, 24, 1},
		{"changing, very weak", func(s float64) float64 { return 8000 + 17000*math.Floor(math.Mod(s*2, 2)) }, 22, 24, 1},
		{"loud, weak", steady(25000), 30, 19, -0.3},
		{"loud, fair", steady(25000), 40, 16, -0.1},
		{"loud, very good", steady(25000), 60, 3, -0.1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			music := testMusic(rand.New(rand.NewPCG(5, 6)), 2*mpxRate, tt.loud)
			ref, _ := testAudio(testIQ(music, 120, 0), false)
			iq := testIQ(music, tt.amp, tt.noise)
			quality := func(x []float64) float64 {
				var p, e float64
				for i := 24000; i < len(ref); i++ {
					p, e = p+ref[i]*ref[i], e+(x[i]-ref[i])*(x[i]-ref[i])
				}
				return 10 * math.Log10(p/e)
			}
			wide, _ := testAudio(iq, false)
			out, db := testAudio(iq, true)
			a, b := quality(wide), quality(out)
			t.Logf("signal %.1f dB: quality %.1f dB without and %.1f dB with the filter", db, a, b)
			if b-a < tt.gain {
				t.Errorf("want an improvement of %.1f dB", tt.gain)
			}
		})
	}
}
