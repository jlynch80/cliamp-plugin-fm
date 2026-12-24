package main

import (
	"io"
	"math"
	"os"
	"os/exec"
	"testing"
)

func TestSignal(t *testing.T) {
	for _, tt := range []struct {
		hz, amp   string
		weather   bool
		low, high float64
	}{
		// The noise in the channel is 32 * 0.21 = 6.7. For 40: 1600/6.7 = 23.8 dB.
		{"96900000", "40", false, 22, 25.5},
		{"96900000", "14", false, 13, 16.5},
		{"96900000", "9", false, 9, 12.5},
		{"99100000", "40", false, 0, 4}, // an empty channel
		{"162400000", "", true, 25, 40},
	} {
		t.Run(tt.hz+"/"+tt.amp, func(t *testing.T) {
			t.Parallel()
			exe, _ := os.Executable()
			hz := map[string]string{"96900000": "97140000", "99100000": "99340000", "162400000": "162640000"}[tt.hz]
			cmd := exec.Command(exe, "-f", hz, "-s", "960000", "-n", "2880000")
			cmd.Env = append(os.Environ(), "FAKE_RTL=ok", "FAKE_AMP="+tt.amp)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Wait()
			r, buf := newReceiver(tt.weather), make([]byte, 96000)
			for {
				if _, err := io.ReadFull(out, buf); err != nil {
					break
				}
				r.process(buf)
			}
			db := r.signal.db()
			t.Logf("%.1f dB", db)
			if db < tt.low || db > tt.high || math.IsNaN(db) {
				t.Errorf("want %.1f to %.1f dB", tt.low, tt.high)
			}
		})
	}
}
