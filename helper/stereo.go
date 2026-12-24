package main

import "math"

// Stereo modes of a session.
const (
	stereoAuto = "auto" // less stereo when the signal is weak
	stereoOn   = "on"
	stereoOff  = "off"
)

const (
	// In auto mode the noise (see noiseAndPilot) sets the stereo width. The
	// left-right signal is at 38 kHz, where FM noise is much stronger.
	stereoFullNoise = 30   // full stereo below this noise
	stereoNoNoise   = 1000 // mono above this noise
	// A station without a pilot is mono.
	stereoMinPilot = 100
	stereoCheck    = 10 // blocks between 2 measurements
	// The discriminator is weaker at 38 kHz: sin(x)/x with x = pi*38/240.
	stereoGain = 1.0424
	// The pilot loop is 5 Hz wide for a normal pilot of 6750 Hz.
	pilotLevel = 6750
	pilotWide  = 2 * math.Pi * 5 / mpxRate
)

// stereoWidth returns the wanted part of the left-right signal, from 0 to 1.
func stereoWidth(mode string, noise, pilot float64) float32 {
	switch {
	case mode == stereoOff || pilot < stereoMinPilot:
		return 0
	case mode == stereoOn:
		return 1
	}
	w := math.Log(stereoNoNoise/max(noise, 1e-9)) / math.Log(stereoNoNoise/stereoFullNoise)
	return float32(max(0, min(1, w)))
}

// stereo recovers the left-right signal of a broadcast station.
type stereo struct {
	phase, speed float64 // of the pilot, in radians and radians per sample
	audio        fir[float32]
	blocks       int
	target       float32 // wanted width
	width        float32 // current width
	low          float32 // left-right signal without treble
}

func newStereo(audio []float32) *stereo {
	return &stereo{speed: 2 * math.Pi * 19000 / mpxRate, audio: fir[float32]{h: audio, dec: 5}}
}

// run returns the left-right signal at the audio rate. A phase-locked loop
// follows the pilot. The carrier has 2 times the pilot frequency.
func (s *stereo) run(mpx []float32, mode string) []float32 {
	if s.blocks%stereoCheck == 1 {
		noise, pilot := noiseAndPilot(mpx)
		s.target = stereoWidth(mode, noise, pilot)
	}
	s.blocks++
	side := make([]float32, len(mpx))
	for i, v := range mpx {
		sin, cos := math.Sincos(s.phase)
		side[i] = v * float32(2*stereoGain*2*sin*cos) // sin(2x) = 2 sin(x) cos(x)
		e := max(-1, min(1, float64(v)*cos*2/pilotLevel))
		s.speed += pilotWide * pilotWide * e
		s.phase += s.speed + 1.414*pilotWide*e
		if s.phase > 2*math.Pi {
			s.phase -= 2 * math.Pi
		}
	}
	return s.audio.run(side, dotR)
}

// blend applies the width to one left-right sample. The width changes slowly,
// because a step is audible. A smaller width removes more treble than bass,
// because the noise is most audible there.
func (s *stereo) blend(v float32) float32 {
	s.width += (s.target - s.width) * (1.0 / (48000 * 0.2))
	s.low += (v - s.low) * 0.23 // 2 kHz
	return s.width * (s.low + s.width*(v-s.low))
}
