package main

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func TestBandLevels(t *testing.T) {
	const n = 1 << 16
	for _, rate := range []int{iqRate, scanRate} {
		rng := rand.New(rand.NewPCG(1, 2))
		x := make([]complex64, n)
		for i := range x {
			sin, cos := math.Sincos(2 * math.Pi * 225000 * float64(i) / float64(rate)) // 100.225 MHz
			x[i] = complex(float32(40*cos+rng.NormFloat64()+20), float32(40*sin+rng.NormFloat64()))
		}
		got := bandLevels(x, rate, 100000, 99800, 12)
		for i, v := range got {
			if i == 8 { // 100.2 to 100.25
				if math.Abs(v-10*math.Log10(1600)) > 0.5 {
					t.Errorf("rate %d: station %.1f dB", rate, v)
				}
				continue
			}
			want := 10 * math.Log10(2*50000/float64(rate))
			if math.Abs(v-want) > 2 {
				t.Errorf("rate %d: step %d has %.1f dB, want %.1f", rate, i, v, want)
			}
		}
	}
}

func TestLiveBandAgreesWithScan(t *testing.T) {
	r, url := testRadio(t)
	post(t, url+"/scan")
	limit := 15 * time.Second
	if raceOn {
		limit = time.Minute
	}
	waitFor(t, "scan", limit, func() bool { return !r.scanStatus().Running })
	all := r.scanStatus().Band
	if all.First != 87800 || len(all.Levels) != (108000-87800)/bandStep {
		t.Fatalf("%d, %d levels", all.First, len(all.Levels))
	}
	post(t, url+"/tune?freq=96.9")
	r.liveBand()
	var live band
	var freq int
	waitFor(t, "live level", 5*time.Second, func() bool { live, freq = r.liveBand(); return len(live.Levels) > 0 })
	if freq != 96900 || len(live.Levels) != 15 {
		t.Fatalf("%d %+v", freq, live)
	}
	for i, v := range live.Levels {
		k := (live.First - all.First) / bandStep
		// The simulated noise has the same power at each sample rate, so a
		// step without a station differs by 10 log (2400/960) = 4 dB.
		if d := v - all.Levels[k+i]; d < -1.5 || d > 5.5 {
			t.Errorf("%d kHz: live %.1f dB, scan %.1f dB", live.First+i*bandStep, v, all.Levels[k+i])
		}
	}
	if top, floor := live.Levels[3], live.Levels[12]; top < floor+15 {
		t.Errorf("station %.1f dB, empty %.1f dB", top, floor)
	}
}
