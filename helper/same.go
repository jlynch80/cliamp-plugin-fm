package main

import (
	"math"
	"math/bits"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SAME is the digital message before and after a weather alert. A header comes
// 3 times, as 520.83 bits per second with a tone of 2083.3 Hz for 1 and
// 1562.5 Hz for 0. After the voice, the text NNNN also comes 3 times.
const (
	sameRate     = 24000
	sameBaud     = 520.0 + 5.0/6
	sameWindow   = 46               // samples in one bit
	sameLongest  = 268              // bytes in one header
	sameWait     = 5 * sameRate / 2 // samples: later bursts are a new message
	samePreamble = 0xABABABAB
	sameGood     = 0.2 // tone quality of a byte: noise alone has 0.09, a clear signal 1
)

var sameHeader = regexp.MustCompile(`^ZCZC-[A-Z]{3}-([A-Z]{3})((?:-[0-9]{6}){1,31})\+([0-9]{4})-([0-9]{7})-([A-Z0-9/ ]{1,8})-`)

// sameDecoder finds SAME messages in the FM signal of a weather station.
type sameDecoder struct {
	mark, space osc64
	ring        [sameWindow]struct {
		m, s complex128
		p    float64
	}
	n           int
	m, s        complex128
	p, dc       float64
	phase, last float64

	shift uint32
	soft  []float64 // bits of the current burst, after the preamble
	good  float64   // quality of the current byte
	sync  bool

	bursts [][]float64
	since  int  // samples since the last burst
	told   bool // the header of these bursts was reported
	header func(string)
	end    func()
}

// osc64 is an oscillator with a fixed frequency.
type osc64 struct{ v, step complex128 }

func newOsc64(hz, rate float64) osc64 {
	sin, cos := math.Sincos(-2 * math.Pi * hz / rate)
	return osc64{1, complex(cos, sin)}
}

func (o *osc64) next() complex128 {
	o.v *= o.step
	return o.v
}

func (o *osc64) fix() {
	o.v /= complex(math.Hypot(real(o.v), imag(o.v)), 0)
}

func newSAME(header func(string), end func()) *sameDecoder {
	return &sameDecoder{mark: newOsc64(4*sameBaud, sameRate), space: newOsc64(3*sameBaud, sameRate), header: header, end: end}
}

func power(c complex128) float64 { return real(c)*real(c) + imag(c)*imag(c) }

func (d *sameDecoder) run(x []float32) {
	d.mark.fix()
	d.space.fix()
	for _, v := range x {
		d.dc += 0.002 * (float64(v) - d.dc)
		a := float64(v) - d.dc
		old := &d.ring[d.n]
		d.n = (d.n + 1) % sameWindow
		m, s, p := complex(a, 0)*d.mark.next(), complex(a, 0)*d.space.next(), a*a
		d.m += m - old.m
		d.s += s - old.s
		d.p += p - old.p
		old.m, old.s, old.p = m, s, p

		pm, ps, all := power(d.m), power(d.s), max(1e-9, d.p*sameWindow/2)
		bit := (pm - ps) / all // from -1 to 1, near 0 without data
		d.since++
		if (bit > 0) != (d.last > 0) { // the edge must be in the middle
			gain := 0.2
			if d.sync {
				gain = 0.06
			}
			d.phase -= gain * (d.phase - 0.5)
		}
		d.last = bit
		if d.phase += sameBaud / sameRate; d.phase >= 1 {
			d.phase--
			d.bit(bit, (pm+ps)/all)
		}
		if d.since > sameWait && len(d.bursts) > 0 && !d.sync {
			d.decide(true)
		}
	}
}

func (d *sameDecoder) bit(v, quality float64) {
	d.shift >>= 1
	if v > 0 {
		d.shift |= 1 << 31
	}
	if !d.sync {
		if bits.OnesCount32(d.shift^samePreamble) <= 2 {
			d.sync, d.soft, d.good = true, nil, 0
		}
		return
	}
	d.soft = append(d.soft, v)
	d.good += quality / 8
	if len(d.soft)%8 != 0 {
		return
	}
	good := d.good
	d.good = 0
	if len(d.soft) == 8 && bits.OnesCount8(byte(d.shift>>24)^0xAB) <= 2 && good > sameGood {
		d.soft = nil // the preamble continues
		return
	}
	if good > sameGood && len(d.soft) < 8*sameLongest {
		return
	}
	d.sync = false
	d.soft = d.soft[:len(d.soft)-8]
	text := sameText(d.soft)
	if strings.HasPrefix(text, "NN") || len(text) == 4 && strings.Count(text, "N") > 2 {
		d.bursts, d.told = nil, false
		d.end()
		return
	}
	if len(text) < 30 {
		return
	}
	d.bursts = append(d.bursts, d.soft)
	d.since = 0
	d.decide(false)
}

func sameText(soft []float64) string {
	b := make([]byte, len(soft)/8)
	for i, v := range soft[:8*len(b)] {
		if v > 0 {
			b[i/8] |= 1 << (i % 8)
		}
	}
	for i := range b {
		b[i] &= 0x7f
	}
	return string(b)
}

// decide reports a header when 2 bursts agree. After the last burst it uses
// the sum of all bursts, which corrects the errors of a weak signal.
func (d *sameDecoder) decide(last bool) {
	if !d.told {
		seen := map[string]bool{}
		var sum []float64
		for _, b := range d.bursts {
			if h := sameHeader.FindString(sameText(b)); h != "" {
				if seen[h] {
					d.told = true
					d.header(h)
					break
				}
				seen[h] = true
			}
			for i, v := range b {
				if i == len(sum) {
					sum = append(sum, 0)
				}
				sum[i] += v
			}
		}
		if h := sameHeader.FindString(sameText(sum)); last && !d.told && h != "" {
			d.header(h)
		}
	}
	if last {
		d.bursts, d.told = nil, false
	}
}

// alert is one message of a weather station.
type alert struct {
	ID      int       `json:"id"`
	Event   string    `json:"event"`
	Name    string    `json:"name"`
	Level   string    `json:"level"` // warning, watch, statement or test
	Areas   []string  `json:"areas"` // county codes
	Station string    `json:"station"`
	Sent    time.Time `json:"sent"`
	Until   time.Time `json:"until"`
	Clock   string    `json:"clock"` // Until in local time
	Ended   bool      `json:"ended"` // the voice message is complete
	header  string
	heard   time.Time
}

func parseAlert(header string, now time.Time) (alert, bool) {
	m := sameHeader.FindStringSubmatch(header)
	if m == nil {
		return alert{}, false
	}
	a := alert{Event: m[1], Areas: strings.Split(m[2][1:], "-"), Station: strings.TrimSpace(m[5]), header: m[0], heard: now}
	a.Name, a.Level = eventName(a.Event)
	num := func(s string) int { v, _ := strconv.Atoi(s); return v }
	day, hour, minute := num(m[4][:3]), num(m[4][3:5]), num(m[4][5:])
	length := time.Duration(num(m[3][:2]))*time.Hour + time.Duration(num(m[3][2:]))*time.Minute
	if day < 1 || day > 366 || hour > 23 || minute > 59 {
		return alert{}, false
	}
	// The header has no year. Take the one that is nearest to now.
	for y := now.UTC().Year() - 1; y <= now.UTC().Year()+1; y++ {
		t := time.Date(y, 1, day, hour, minute, 0, 0, time.UTC)
		if a.Sent.IsZero() || t.Sub(now).Abs() < a.Sent.Sub(now).Abs() {
			a.Sent = t
		}
	}
	a.Until = a.Sent.Add(length)
	a.Clock = a.Until.Local().Format("3:04 PM")
	return a, true
}

const (
	levelWarning   = "warning"
	levelWatch     = "watch"
	levelStatement = "statement"
	levelTest      = "test"
)

var events = map[string]string{
	"ADR": "Administrative message", "AVA": "Avalanche watch", "AVW": "Avalanche warning",
	"BLU": "Blue alert", "BZW": "Blizzard warning", "CAE": "Child abduction emergency",
	"CDW": "Civil danger warning", "CEM": "Civil emergency message", "CFA": "Coastal flood watch",
	"CFW": "Coastal flood warning", "DMO": "Demonstration", "DSW": "Dust storm warning",
	"EAN": "National emergency", "EQW": "Earthquake warning", "EVI": "Evacuation immediate",
	"EWW": "Extreme wind warning", "FFA": "Flash flood watch", "FFS": "Flash flood statement",
	"FFW": "Flash flood warning", "FLA": "Flood watch", "FLS": "Flood statement",
	"FLW": "Flood warning", "FRW": "Fire warning", "FSW": "Flash freeze warning",
	"FZW": "Freeze warning", "HLS": "Hurricane statement", "HMW": "Hazardous materials warning",
	"HUA": "Hurricane watch", "HUW": "Hurricane warning", "HWA": "High wind watch",
	"HWW": "High wind warning", "LAE": "Local area emergency", "LEW": "Law enforcement warning",
	"MEP": "Missing and endangered persons", "NIC": "National information", "NMN": "Network message",
	"NPT": "National test", "NUW": "Nuclear power plant warning", "RHW": "Radiological hazard warning",
	"RMT": "Monthly test", "RWT": "Weekly test", "SMW": "Special marine warning",
	"SPS": "Special weather statement", "SPW": "Shelter in place warning", "SQW": "Snow squall warning",
	"SSA": "Storm surge watch", "SSW": "Storm surge warning", "SVA": "Severe thunderstorm watch",
	"SVR": "Severe thunderstorm warning", "SVS": "Severe weather statement", "TOA": "Tornado watch",
	"TOE": "911 telephone outage", "TOR": "Tornado warning", "TRA": "Tropical storm watch",
	"TRW": "Tropical storm warning", "TSA": "Tsunami watch", "TSW": "Tsunami warning",
	"VOW": "Volcano warning", "WSA": "Winter storm watch", "WSW": "Winter storm warning",
}

// eventName returns the name and the level of an event code. The last letter
// gives the level of most codes, also of new ones.
func eventName(code string) (name, level string) {
	name = events[code]
	switch code {
	case "SVR", "TOR", "EAN", "EVI", "CEM", "CAE", "BLU", "LAE", "TOE":
		return name, levelWarning
	case "RWT", "RMT", "NPT", "DMO", "NMN", "ADR", "NIC":
		return name, levelTest
	}
	level = levelStatement
	switch code[2] {
	case 'W', 'E':
		level = levelWarning
	case 'A':
		level = levelWatch
	case 'T':
		level = levelTest
	}
	if name == "" {
		name = "Weather " + level + " " + code
	}
	return name, level
}
