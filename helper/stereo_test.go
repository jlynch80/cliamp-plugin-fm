package main

import (
	"math"
	"testing"
)

func TestStereo(t *testing.T) {
	for _, mode := range []string{"auto", "off"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			_, url := testRadio(t)
			if code, out := post(t, url+"/tune?freq=96.9&stereo="+mode); code != 200 {
				t.Fatalf("%d %v", code, out)
			}
			_, l, r := listen(t, url+"/stream/96.9.wav", 4)
			l, r = l[len(l)*3/4:], r[len(r)*3/4:]
			own, rest := tone(l, 1000, 48000)
			other, _ := tone(l, 1500, 48000)
			right, _ := tone(r, 1500, 48000)
			leak, _ := tone(r, 1000, 48000)
			t.Logf("left %.3f, right %.3f, separation %.0f and %.0f dB, rest %.4f", own, right,
				20*math.Log10(own/other), 20*math.Log10(right/leak), rest)
			if mode == "off" {
				if math.Abs(own-leak) > 0.001 || math.Abs(other-right) > 0.001 || own < 0.2 {
					t.Error("the channels are not the same")
				}
			} else if own < 0.4 || right < 0.4 || other > own/30 || leak > right/30 || rest > own/20 {
				t.Error("the channels are not separate")
			}
		})
	}
}

func TestStereoWidth(t *testing.T) {
	for _, tt := range []struct {
		mode         string
		noise, pilot float64
		low, high    float32
	}{
		{stereoAuto, 1, 9999, 1, 1},
		{stereoAuto, 170, 9999, 0.4, 0.6},
		{stereoAuto, 1200, 500, 0, 0},
		{stereoAuto, 1, 20, 0, 0},
		{stereoOn, 900, 500, 1, 1},
		{stereoOff, 1, 9999, 0, 0},
	} {
		if w := stereoWidth(tt.mode, tt.noise, tt.pilot); w < tt.low || w > tt.high {
			t.Errorf("%+v: width %.2f", tt, w)
		}
	}
}
