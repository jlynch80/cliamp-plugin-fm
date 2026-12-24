package main

import "math"

const (
	iqRate    = 960000 // samples per second from the adapter while you listen
	tuneAbove = 240000 // tune this much above the station, away from the centre spike
	mpxRate   = 240000 // rate of the demodulated FM signal
)

// lowpass designs a Hamming-window low-pass filter.
func lowpass(cut, rate float64, taps int) []float32 {
	h, sum := make([]float64, taps), 0.0
	for i := range h {
		x := float64(i) - float64(taps-1)/2
		v := 2 * cut / rate
		if x != 0 {
			v = math.Sin(2*math.Pi*cut/rate*x) / (math.Pi * x)
		}
		h[i] = v * (0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/float64(taps-1)))
		sum += h[i]
	}
	out := make([]float32, taps)
	for i := range h {
		out[i] = float32(h[i] / sum)
	}
	return out
}

// fir filters and decimates a stream. It keeps its history between blocks.
type fir[T float32 | complex64] struct {
	h   []float32
	dec int
	buf []T
}

func (f *fir[T]) run(in []T, dot func(h []float32, x []T) T) []T {
	f.buf = append(f.buf, in...)
	var out []T
	i := 0
	for ; i+len(f.h) <= len(f.buf); i += f.dec {
		out = append(out, dot(f.h, f.buf[i:i+len(f.h)]))
	}
	if i > len(f.buf) { // the decimation step passed the end of the block
		i = len(f.buf)
	}
	n := copy(f.buf, f.buf[i:])
	f.buf = f.buf[:n]
	return out
}

func dotR(h []float32, x []float32) float32 {
	var s float32
	for i, v := range h {
		s += v * x[i]
	}
	return s
}

func dotC(h []float32, x []complex64) complex64 {
	var re, im float32
	for i, v := range h {
		re += v * real(x[i])
		im += v * imag(x[i])
	}
	return complex(re, im)
}

// osc shifts a signal in frequency.
type osc struct{ phase float64 }

func (o *osc) mix(x []complex64, hz, rate float64) {
	step := 2 * math.Pi * hz / rate
	s, c := math.Sincos(o.phase)
	w := complex(c, s)
	s, c = math.Sincos(step)
	rot := complex(c, s)
	for i := range x {
		x[i] *= complex64(w)
		w *= rot
	}
	o.phase = math.Mod(o.phase+step*float64(len(x)), 2*math.Pi)
}

// discriminator converts frequency deviation to a level in Hz.
type discriminator struct{ last complex64 }

func (d *discriminator) run(x []complex64, rate float64) []float32 {
	out := make([]float32, len(x))
	k := rate / (2 * math.Pi)
	for i, v := range x {
		p := v * complex(real(d.last), -imag(d.last))
		out[i] = float32(math.Atan2(float64(imag(p)), float64(real(p))) * k)
		d.last = v
	}
	return out
}

func iqToComplex(b []byte) []complex64 {
	out := make([]complex64, len(b)/2)
	for i := range out {
		out[i] = complex(float32(b[2*i])-127.5, float32(b[2*i+1])-127.5)
	}
	return out
}

// receiver converts adapter samples to audio for one station: stereo for
// broadcast FM, mono for weather radio.
type receiver struct {
	weather bool
	rate    int // audio rate
	shift   osc
	channel fir[complex64]
	disc    discriminator
	audio   fir[float32]
	gain    float32
	signal  signal
	// broadcast FM
	weak  *weakFilter
	mode  string // stereo mode
	side  *stereo
	left  tail
	right tail
	// weather radio
	narrow fir[complex64]
	afc    osc
	offset float64
}

func newReceiver(weather bool) *receiver {
	r := &receiver{weather: weather, rate: 48000, gain: 0.8 / 75000, mode: stereoAuto,
		channel: fir[complex64]{h: lowpass(100000, iqRate, 64), dec: iqRate / mpxRate},
		audio:   fir[float32]{h: lowpass(16500, mpxRate, 241), dec: 5}}
	if weather {
		r.rate, r.gain = 24000, 1.0/10000
		r.narrow = fir[complex64]{h: lowpass(8000, mpxRate, 401), dec: 10}
		h, low := lowpass(3500, 24000, 121), lowpass(250, 24000, 121)
		for i := range h {
			h[i] -= low[i]
		}
		r.audio = fir[float32]{h: h, dec: 1}
	} else {
		r.side, r.weak = newStereo(r.audio.h), newWeakFilter()
	}
	return r
}

// channels returns the number of audio channels.
func channels(weather bool) int {
	if weather {
		return 1
	}
	return 2
}

// process returns 16-bit audio, and the full FM signal of a broadcast station.
func (r *receiver) process(iq []byte) (pcm []byte, mpx []float32) {
	x := iqToComplex(iq)
	r.shift.mix(x, tuneAbove, iqRate)
	x = r.channel.run(x, dotC)
	var mono []float32
	if r.weather {
		r.afc.mix(x, -r.offset, mpxRate)
		x = r.narrow.run(x, dotC)
		r.signal.run(x)
		mpx = r.disc.run(x, 24000)
		// The crystal error is some kHz at 162 MHz. Follow the mean frequency.
		r.offset = max(-6000, min(6000, r.offset+0.1*mean(mpx)))
		mono = mpx
	} else {
		r.signal.run(x)
		mpx, mono = r.weak.run(x, &r.disc, r.signal.db())
	}
	a := r.audio.run(mono, dotR)
	pcm = make([]byte, 0, 2*channels(r.weather)*len(a))
	if r.weather {
		for _, v := range a {
			pcm = appendSample(pcm, v*r.gain)
		}
		return pcm, mpx
	}
	side := r.side.run(mpx, r.mode)
	for i, v := range a {
		d := r.side.blend(side[i])
		pcm = appendSample(pcm, r.left.run((v+d)*r.gain))
		pcm = appendSample(pcm, r.right.run((v-d)*r.gain))
	}
	return pcm, mpx
}

func appendSample(pcm []byte, v float32) []byte {
	s := int16(max(-1, min(1, v)) * 32000)
	return append(pcm, byte(s), byte(s>>8))
}

// tail corrects the treble of one channel and removes its constant level.
type tail struct{ deemph, dcIn, dcOut float32 }

func (t *tail) run(v float32) float32 {
	t.deemph += deemphasis * (v - t.deemph)
	t.dcOut = t.deemph - t.dcIn + 0.999*t.dcOut
	t.dcIn = t.deemph
	return t.dcOut
}

// The USA uses 75 microseconds for the treble correction.
var deemphasis = float32(1 - math.Exp(-1/(48000*75e-6)))

func mean(x []float32) float64 {
	if len(x) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range x {
		s += float64(v)
	}
	return s / float64(len(x))
}

// noiseAndPilot measures an FM signal. The bands beside the 19 kHz pilot are
// empty on a real station, so their level (Hz^2/Hz) shows the noise. pilot is
// the ratio of the pilot tone to that noise.
func noiseAndPilot(mpx []float32) (noise, pilot float64) {
	power := func(hz float64) float64 {
		n := float64(len(mpx))
		c := 2 * math.Cos(2*math.Pi*hz/mpxRate)
		var a, b float64
		for i, v := range mpx { // Goertzel with a Hann window
			w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/n)
			a, b = float64(v)*w+c*a-b, a
		}
		return (a*a + b*b - c*a*b) / (n * 0.375 * mpxRate)
	}
	count := 0.0
	for d := 1000.0; d <= 2500; d += 150 {
		noise += power(19000-d) + power(19000+d)
		count += 2
	}
	noise /= count
	peak := 0.0
	for d := -4.0; d <= 4; d += 2 {
		peak = max(peak, power(19000+d))
	}
	return noise, peak / max(noise, 1e-9)
}
