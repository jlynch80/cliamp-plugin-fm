package main

import (
	"bufio"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"
	"time"
)

// The test binary also acts as rtl_sdr. It makes adapter samples for a small
// radio band: 96.9 stereo with RDS (1000 Hz left, 1500 Hz right), 101.1 mono and weak, 162.400 weather.
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_RTL"); mode != "" {
		fakeRTL(mode)
		return
	}
	exe, _ := os.Executable()
	if os.Getenv("CLIAMP_FM_RTL_SDR") == "" {
		os.Setenv("CLIAMP_FM_RTL_SDR", exe)
	}
	os.Setenv("FAKE_RTL", "ok")
	os.Exit(m.Run())
}

type fakeStation struct {
	hz, amp float64
	signal  func(t float64) float64 // deviation in Hz
	phase   float64
}

func fakeBand() []*fakeStation {
	const tau = 2 * math.Pi
	bits := rdsTestBits()
	amp := 40.0
	if v, err := strconv.ParseFloat(os.Getenv("FAKE_AMP"), 64); err == nil {
		amp = v
	}
	weather := func(t float64) float64 { return 3000 * math.Sin(tau*1000*t) }
	if at, err := strconv.ParseFloat(os.Getenv("FAKE_ALERT"), 64); err == nil {
		now := time.Now().UTC()
		x := sameMessage(fmt.Sprintf("ZCZC-WXR-TOR-040109+0045-%03d%s-KTST/NWS-", now.YearDay(), now.Format("1504")))
		weather = func(t float64) float64 {
			if i := int((t - at) * sameRate); i >= 0 && i < len(x) {
				return 4000 * x[i]
			}
			return 1500 * math.Sin(tau*700*t)
		}
	}
	return []*fakeStation{
		{hz: 96.9e6, amp: amp, signal: func(t float64) float64 {
			l, r := 60000*math.Sin(tau*1000*t), 60000*math.Sin(tau*1500*t)
			return (l+r)/2 + (l-r)/2*math.Sin(tau*38000*t) + 6750*math.Sin(tau*19000*t) + 3000*rdsWave(bits, t)
		}},
		{hz: 101.1e6, amp: 12, signal: func(t float64) float64 { return 40000 * math.Sin(tau*400*t) }},
		{hz: 162.397e6, amp: 25, signal: weather},
	}
}

func fakeRTL(mode string) {
	if mode == "busy" {
		fmt.Fprintln(os.Stderr, "usb_claim_interface error -6\nFailed to open rtlsdr device #0.")
		os.Exit(1)
	}
	arg := map[string]float64{}
	for i := 1; i+1 < len(os.Args); i += 2 {
		arg[os.Args[i]], _ = strconv.ParseFloat(os.Args[i+1], 64)
	}
	centre, rate, count := arg["-f"], arg["-s"], int(arg["-n"])
	var on []*fakeStation
	for _, s := range fakeBand() {
		if math.Abs(s.hz-centre) < rate/2 {
			on = append(on, s)
		}
	}
	rng := rand.New(rand.NewPCG(1, 2))
	noise := make([]float64, 1<<16)
	for i := range noise {
		noise[i] = 4 * rng.NormFloat64()
	}
	out := bufio.NewWriterSize(os.Stdout, 1<<16)
	defer out.Flush()
	begin := time.Now()
	for n := 0; count == 0 || n < count; n++ {
		t := float64(n) / rate
		k := rng.Uint32()
		re, im := noise[k&0xffff], noise[k>>16]
		for _, s := range on {
			s.phase = math.Mod(s.phase+2*math.Pi*(s.hz-centre+s.signal(t))/rate, 2*math.Pi)
			sin, cos := math.Sincos(s.phase)
			re += s.amp * cos
			im += s.amp * sin
		}
		out.WriteByte(byte(max(0, min(255, re+127.5))))
		if out.WriteByte(byte(max(0, min(255, im+127.5)))) != nil {
			return
		}
		if count == 0 && n%9600 == 0 {
			time.Sleep(time.Until(begin.Add(time.Duration(t * 1e9))))
		}
	}
}

const (
	testPI   = 0x1000 + 19*676 + 18*26 + 19 // KTST
	testText = "Se\x9aorita - The Test Band\r"
)

// rdsTestBits returns the symbol signs of repeated 0A and 2A groups.
func rdsTestBits() []byte {
	text := testText
	for len(text)%4 != 0 {
		text += " "
	}
	var bits []byte
	group := func(b, c, d uint16) {
		offsets := []uint32{offsetA, offsetB, offsetC, offsetD}
		for i, v := range []uint16{testPI, b, c, d} {
			w := uint32(v) << 10
			w |= rdsCheck(w) ^ offsets[i]
			for k := 25; k >= 0; k-- {
				bits = append(bits, byte(w>>k&1))
			}
		}
	}
	two := func(s string) uint16 { return uint16(s[0])<<8 | uint16(s[1]) }
	for i := range len(text) / 4 * 4 {
		group(uint16(i%4), 0xE0E0, two("TESTROCK"[i%4*2:]))
		k := i % (len(text) / 4)
		group(2<<12|uint16(k), two(text[4*k:]), two(text[4*k+2:]))
	}
	bits = append(bits, bits...) // an even number of changes: the end joins the start
	last := byte(0)
	for i := range bits {
		last ^= bits[i]
		bits[i] = last
	}
	return bits
}

func rdsWave(bits []byte, t float64) float64 {
	p := t * 1187.5
	k := math.Floor(p)
	v := math.Sin(2*math.Pi*(p-k)) * math.Cos(2*math.Pi*57000*t+1)
	if bits[int(k)%len(bits)] == 0 {
		return -v
	}
	return v
}
