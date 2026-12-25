package main

import (
	"math"
	"math/bits"
	"math/cmplx"
	"time"
)

const (
	bandStep = 50 // kHz for one level
	bandFFT  = 2048
	// A listener receives this much below and above the station, in kHz.
	bandBelow = 150
	bandAbove = 600
	bandLease = 3 * time.Second
)

// band has the strength of a frequency range, one value for each bandStep.
type band struct {
	First  int       `json:"first"` // kHz, start of the first step
	Step   int       `json:"step"`
	Levels []float64 `json:"levels"` // in dB
}

// fft changes x to its spectrum. The length must be a power of 2.
func fft(x []complex128) {
	n := len(x)
	shift := 64 - bits.TrailingZeros(uint(n))
	for i := range x {
		if j := int(bits.Reverse64(uint64(i)) >> shift); j > i {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size *= 2 {
		step := cmplx.Rect(1, -2*math.Pi/float64(size))
		for at := 0; at < n; at += size {
			w := complex(1, 0)
			for k := at; k < at+size/2; k++ {
				a, b := x[k], w*x[k+size/2]
				x[k], x[k+size/2] = a+b, a-b
				w *= step
			}
		}
	}
}

// bandLevels measures count steps from the frequency first. The result does
// not depend on the sample rate, so a scan and a listener agree.
func bandLevels(x []complex64, rate, centre, first, count int) []float64 {
	sum := make([]float64, bandFFT)
	buf := make([]complex128, bandFFT)
	runs := 0
	for ; len(x) >= bandFFT; x = x[bandFFT:] {
		for i := range buf {
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/bandFFT)
			buf[i] = complex128(x[i]) * complex(w, 0)
		}
		fft(buf)
		for i, v := range buf {
			sum[i] += real(v)*real(v) + imag(v)*imag(v)
		}
		runs++
	}
	// The adapter has a spike at its centre. Use the level beside it.
	const spike = 6
	beside := (sum[spike+1] + sum[bandFFT-spike-1]) / 2
	for i := -spike; i <= spike; i++ {
		sum[(i+bandFFT)%bandFFT] = beside
	}
	bin := float64(rate) / bandFFT // Hz
	scale := 1 / (float64(max(1, runs)) * bandFFT * bandFFT * 0.375)
	out := make([]float64, count)
	for i := range out {
		low := float64((first+i*bandStep-centre)*1000) / bin
		high := low + bandStep*1000/bin
		power := 0.0
		from, to := int(math.Ceil(low)), int(math.Ceil(high))
		for k := from; k < to; k++ {
			power += sum[(k+bandFFT)%bandFFT]
		}
		power *= (high - low) / float64(max(1, to-from))
		out[i] = math.Round(100*math.Log10(max(1e-9, power*scale))) / 10
	}
	return out
}

// liveBand returns the range around the station that plays now. The first
// request only asks for samples.
func (r *radio) liveBand() (out band, freq int) {
	s := r.current()
	if s == nil || !s.alive() || isWeather(s.freq) {
		return band{Levels: []float64{}}, 0
	}
	s.mu.Lock()
	s.bandUntil = time.Now().Add(bandLease)
	raw := s.raw
	s.mu.Unlock()
	out = band{First: s.freq - bandBelow, Step: bandStep, Levels: []float64{}}
	if raw != nil {
		out.Levels = bandLevels(iqToComplex(raw), iqRate, s.freq+tuneAbove/1000, out.First, (bandBelow+bandAbove)/bandStep)
	}
	return out, s.freq
}

// saveRaw keeps the newest samples while somebody looks at the band.
func (s *session) saveRaw(iq []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().After(s.bandUntil) {
		s.raw = nil
		return
	}
	s.raw = append([]byte(nil), iq...) // a reader can still use the old one
}
