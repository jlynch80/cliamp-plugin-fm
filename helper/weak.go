package main

import "math"

const (
	weakTaps = 47
	weakFull = 7  // dB: below this signal only the narrow filter is used
	weakNone = 11 // dB: above this signal a narrow filter has no benefit
)

// weakFilter reduces the noise of a weak station with a narrower channel. Loud
// sound needs a wide channel, so the width follows the loudness.
type weakFilter struct {
	off   bool // for tests: always use the wide channel
	hist  []complex64
	disc  discriminator
	audio fir[float32] // for the measurement of the loudness
	loud  float64
	part  float64 // of the narrow signal in the output, from 0 to 1
}

func newWeakFilter() *weakFilter {
	return &weakFilter{hist: make([]complex64, weakTaps-1), audio: fir[float32]{h: lowpass(12000, mpxRate, 121), dec: 5}}
}

// run demodulates the channel. mpx is the full signal, which the pilot, the
// left-right signal and RDS need. mono has less noise if the station is weak.
func (w *weakFilter) run(x []complex64, full *discriminator, db float64) (mpx, mono []float32) {
	buf := append(w.hist, x...)
	w.hist = append([]complex64(nil), buf[len(x):]...)
	mpx = full.run(buf[weakTaps/2:][:len(x)], mpxRate) // the same delay as the filter
	want := max(0, min(1, (weakNone-db)/(weakNone-weakFull)))
	if w.off || len(x) == 0 || want == 0 && w.part == 0 {
		return mpx, mpx
	}
	f := fir[complex64]{h: lowpass(w.cut(mpx), mpxRate, weakTaps), dec: 1, buf: buf}
	narrow := w.disc.run(f.run(nil, dotC), mpxRate)
	mono = make([]float32, len(mpx))
	for i, v := range mpx {
		k := float32(w.part + (want-w.part)*float64(i)/float64(len(mpx)))
		mono[i] = v + k*(narrow[i]-v)
	}
	w.part = want
	return mpx, mono
}

// cut returns the filter limit in Hz for the loudness of this block. After a
// loud block the limit falls slowly.
func (w *weakFilter) cut(mpx []float32) float64 {
	a := w.audio.run(mpx, dotR)
	mid, power := mean(a), 0.0
	for _, v := range a {
		power += (float64(v) - mid) * (float64(v) - mid)
	}
	level := math.Sqrt(power / float64(max(1, len(a))))
	w.loud = max(level, w.loud+0.05*(level-w.loud))
	// The station is not exactly in the centre: mid is the difference.
	return min(85000, 35000+1.7*w.loud+math.Abs(mid))
}
