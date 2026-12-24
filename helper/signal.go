package main

import "math"

const signalMax = 40 // dB

// signal measures the strength of a station as the ratio of the carrier to the
// noise in its channel. An FM carrier has a constant amplitude, so the changes
// of the amplitude show the noise. The volume of the music has no effect.
type signal struct{ carrier, noise float64 }

func (s *signal) run(x []complex64) {
	if len(x) == 0 {
		return
	}
	var m2, m4 float64 // the mean of the second and fourth powers
	for _, v := range x {
		p := float64(real(v))*float64(real(v)) + float64(imag(v))*float64(imag(v))
		m2 += p
		m4 += p * p
	}
	m2 /= float64(len(x))
	m4 /= float64(len(x))
	c := math.Sqrt(max(0, 2*m2*m2-m4))
	k := 0.1 // each block has 50 ms: the time constant is 0.5 s
	if s.carrier+s.noise == 0 {
		k = 1
	}
	s.carrier += k * (c - s.carrier)
	s.noise += k * (m2 - c - s.noise)
}

// db returns the ratio in dB, from 0 to signalMax.
func (s *signal) db() float64 {
	if s.carrier <= 0 {
		return 0
	}
	return max(0, min(signalMax, 10*math.Log10(s.carrier/max(s.noise, s.carrier*1e-6))))
}
