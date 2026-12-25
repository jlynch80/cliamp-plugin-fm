package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A frequency is in kHz.
func parseFreq(s string) (int, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%q is not a frequency", s)
	}
	khz := int(math.Round(v * 1000))
	if khz >= 87500 && khz <= 108000 || isWeather(khz) {
		return khz, nil
	}
	return 0, fmt.Errorf("%s MHz is outside 87.5-108 MHz and the weather channels", s)
}

func isWeather(khz int) bool { return khz >= 162400 && khz <= 162550 }

func freqName(khz int) string {
	return strconv.FormatFloat(float64(khz)/1000, 'f', -1, 64)
}

// capture is one run of rtl_sdr.
type capture struct {
	cmd    *exec.Cmd
	out    io.ReadCloser
	stderr bytes.Buffer
}

func startCapture(hz, rate int, gain string, samples int) (*capture, error) {
	args := []string{"-f", strconv.Itoa(hz), "-s", strconv.Itoa(rate), "-g", gain, "-b", "16384"}
	if samples > 0 {
		args = append(args, "-n", strconv.Itoa(samples))
	}
	c := &capture{cmd: exec.Command(cmp.Or(os.Getenv("CLIAMP_FM_RTL_SDR"), "rtl_sdr"), append(args, "-")...)}
	c.cmd.Stderr = &c.stderr
	var err error
	if c.out, err = c.cmd.StdoutPipe(); err != nil {
		return nil, err
	}
	if err := c.cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("rtl_sdr is not installed. Install the rtl-sdr package")
		}
		return nil, err
	}
	return c, nil
}

// stop ends rtl_sdr and waits, so the adapter is free when it returns.
func (c *capture) stop() {
	c.cmd.Process.Signal(os.Interrupt)
	t := time.AfterFunc(2*time.Second, func() { c.cmd.Process.Kill() })
	io.Copy(io.Discard, c.out)
	c.cmd.Wait()
	t.Stop()
}

// failure explains why rtl_sdr gave no samples. Call it after stop.
func (c *capture) failure() error {
	msg := c.stderr.String()
	switch {
	case strings.Contains(msg, "No supported devices"):
		return errors.New("the USB radio adapter is not connected")
	case strings.Contains(msg, "usb_claim_interface"), strings.Contains(msg, "Device or resource busy"):
		if name := adapterUser(); name != "" {
			return fmt.Errorf("adapter in use by %s. Close it and try again", name)
		}
		return errors.New("adapter in use by another program. Close it and try again")
	case strings.Contains(msg, "usb_open error -3"):
		return errors.New("no permission to open the USB adapter")
	}
	return errors.New("no data from the USB adapter. Disconnect it, connect it and try again")
}

// adapterUser names the program that holds an RTL2832 adapter open.
func adapterUser() string {
	ids, _ := filepath.Glob("/sys/bus/usb/devices/*/idVendor")
	for _, f := range ids {
		read := func(name string) string {
			b, _ := os.ReadFile(filepath.Join(filepath.Dir(f), name))
			return strings.TrimSpace(string(b))
		}
		if p := read("idProduct"); read("idVendor") != "0bda" || p != "2838" && p != "2832" {
			continue
		}
		bus, _ := strconv.Atoi(read("busnum"))
		dev, _ := strconv.Atoi(read("devnum"))
		node := fmt.Sprintf("/dev/bus/usb/%03d/%03d", bus, dev)
		fds, _ := filepath.Glob("/proc/[0-9]*/fd/*")
		for _, fd := range fds {
			if target, err := os.Readlink(fd); err == nil && target == node {
				pid := strings.Split(fd, "/")[2]
				name, _ := os.ReadFile("/proc/" + pid + "/comm")
				return strings.TrimSpace(string(name)) + " (process " + pid + ")"
			}
		}
	}
	return ""
}

// session plays one station to its listeners.
type session struct {
	freq     int
	rate     int
	cap      *capture
	done     chan struct{} // closed when the samples end
	replaced chan struct{} // closed when another station takes the adapter

	mu        sync.Mutex
	listeners map[chan []byte]bool // recordings
	players   []*player
	line      *timeline
	paused    bool // the player will continue at pausedAt
	pausedAt  int64
	pauseTime time.Time
	lastUse   time.Time
	title     string  // song or program text from RDS
	name      string  // station name from RDS
	swap      bool    // the station sends "title - artist"
	stereo    string  // stereo mode
	width     int     // stereo width in percent
	signal    float64 // in dB
	same      *sameDecoder
	bandUntil time.Time // somebody looks at the band
	raw       []byte    // the newest samples for it
}

func (s *session) join() chan []byte {
	ch := make(chan []byte, 50)
	s.mu.Lock()
	s.listeners[ch] = true
	s.mu.Unlock()
	return ch
}

func (s *session) leave(ch chan []byte) {
	s.mu.Lock()
	delete(s.listeners, ch)
	s.lastUse = time.Now()
	s.mu.Unlock()
}

func (s *session) idle(d time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paused && time.Since(s.pauseTime) < shiftMax {
		return false
	}
	return len(s.listeners)+len(s.players) == 0 && time.Since(s.lastUse) > d
}

func (s *session) send(pcm []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.line.write(pcm); err != nil { // the disk is full
		s.line.size = s.line.bytes(shiftMemory)
		s.line.ring.Close()
		s.line.ring = make(memory, s.line.size)
		s.line.write(pcm)
	}
	for ch := range s.listeners {
		select {
		case ch <- pcm:
		default: // a paused player does not read: drop the oldest block
			select {
			case <-ch:
			default:
			}
			ch <- pcm
		}
	}
}

func (s *session) run(first []byte) {
	defer close(s.done)
	defer func() {
		s.mu.Lock()
		s.line.ring.Close()
		s.mu.Unlock()
	}()
	r := newReceiver(isWeather(s.freq))
	buf, data := first, newRDS()
	for {
		s.mu.Lock()
		r.mode = s.stereo
		s.mu.Unlock()
		s.saveRaw(buf)
		pcm, mpx := r.process(buf)
		s.send(pcm)
		s.mu.Lock()
		s.signal = math.Round(10*r.signal.db()) / 10
		s.mu.Unlock()
		if s.same != nil {
			s.same.run(mpx)
		}
		if !r.weather {
			data.run(mpx)
			s.mu.Lock()
			s.title, s.name = data.blocks.info.song(s.swap), data.blocks.info.station()
			s.line.setTitle(s.title)
			s.width = int(math.Round(100 * float64(r.side.width)))
			s.mu.Unlock()
		}
		if _, err := io.ReadFull(s.cap.out, buf); err != nil {
			return
		}
	}
}

func (s *session) alive() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

type station struct {
	Freq   string  `json:"freq"`
	Noise  float64 `json:"noise"`
	Stereo bool    `json:"stereo"`
}

type scanState struct {
	Running  bool      `json:"running"`
	Done     int       `json:"done"`
	Total    int       `json:"total"`
	Stations []station `json:"stations"`
	Band     band      `json:"band"`
	Error    string    `json:"error,omitempty"`
}

// radio owns the adapter. Only one session or scan runs at a time.
type radio struct {
	gain string
	dir  string // for recordings

	tuneMu sync.Mutex // one change of station at a time
	mu     sync.Mutex
	cur    *session
	rec    *recording // the last one
	scan   scanState
	used   time.Time
	alerts alerts
}

func (r *radio) current() *session {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// release stops the current session. The caller holds tuneMu.
func (r *radio) release() {
	r.mu.Lock()
	s := r.cur
	r.cur, r.used = nil, time.Now()
	r.mu.Unlock()
	if s != nil {
		close(s.replaced)
		s.cap.cmd.Process.Signal(os.Interrupt)
		kill := time.AfterFunc(2*time.Second, func() { s.cap.cmd.Process.Kill() })
		<-s.done
		kill.Stop()
		s.cap.stop()
	}
}

func (r *radio) tune(freq int) (*session, error) {
	r.tuneMu.Lock()
	defer r.tuneMu.Unlock()
	return r.tuneLocked(freq, false)
}

// tuneLocked needs tuneMu. quiet is for a watch: it keeps less sound.
func (r *radio) tuneLocked(freq int, quiet bool) (*session, error) {
	if s := r.current(); s != nil && s.freq == freq && s.alive() {
		s.mu.Lock()
		s.lastUse = time.Now()
		s.mu.Unlock()
		return s, nil
	}
	if r.scanning() {
		return nil, errors.New("a station scan is in progress. Wait until it ends")
	}
	r.release()
	c, err := startCapture(freq*1000+tuneAbove, iqRate, r.gain, 0)
	if err != nil {
		return nil, err
	}
	first := make([]byte, 2*iqRate/20) // 50 ms
	limit := time.AfterFunc(4*time.Second, func() { c.cmd.Process.Kill() })
	_, err = io.ReadFull(c.out, first)
	if !limit.Stop() || err != nil {
		c.stop()
		return nil, c.failure()
	}
	s := &session{freq: freq, rate: 48000, stereo: stereoAuto, cap: c, lastUse: time.Now(),
		done: make(chan struct{}), replaced: make(chan struct{}), listeners: map[chan []byte]bool{}}
	if isWeather(freq) {
		s.rate = 24000
	}
	if quiet {
		s.line = shortTimeline(s.rate, channels(isWeather(freq)))
	} else {
		s.line = newTimeline(s.rate, channels(isWeather(freq)))
	}
	if isWeather(freq) {
		s.same = newSAME(r.addAlert, r.endAlert)
	}
	r.mu.Lock()
	r.cur = s
	r.mu.Unlock()
	go s.run(first)
	return s, nil
}

func (r *radio) scanning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.scan.Running
}

func (r *radio) scanStatus() scanState {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.scan
	out.Stations = slices.Clone(out.Stations)
	return out
}

const (
	scanRate   = 2400000
	scanFirst  = 87900
	scanLast   = 107900
	scanStep   = 200
	scanGroup  = 10  // channels in one capture
	scanSettle = 0.1 // seconds to skip after a change of frequency
	scanListen = 0.3
	// A usable station has little noise or a clear pilot. See noiseAndPilot.
	// An empty channel has a noise above 8000 and a pilot below 60.
	scanMaxNoise = 1500
	scanMinPilot = 150
)

type channel struct {
	freq                        int
	level, noise, pilot, offset float64
}

func (c channel) usable() bool {
	return (c.noise < scanMaxNoise || c.pilot > scanMinPilot) && math.Abs(c.offset) < 30000
}

func (r *radio) startScan() {
	r.tuneMu.Lock()
	defer r.tuneMu.Unlock()
	if r.scanning() {
		return
	}
	r.release()
	count := (scanLast-scanFirst)/scanStep + 1
	r.mu.Lock()
	r.scan = scanState{Running: true, Total: (count + scanGroup - 1) / scanGroup}
	r.mu.Unlock()
	go func() {
		found, levels, err := r.scanBand()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.scan.Running, r.used = false, time.Now()
		if err != nil {
			r.scan.Error = err.Error()
			return
		}
		r.scan.Stations, r.scan.Band = found, levels
	}()
}

func (r *radio) scanBand() ([]station, band, error) {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		all   []channel
		out   = band{First: scanFirst - scanStep/2, Step: bandStep, Levels: make([]float64, (scanLast-scanFirst+scanStep)/bandStep)}
		slots = make(chan struct{}, 2) // limit the CPU and memory use
	)
	defer wg.Wait()
	for low := scanFirst; low <= scanLast; low += scanGroup * scanStep {
		// The centre is between two channels, so its spike is on no station.
		centre := low + scanGroup*scanStep/2 - scanStep/2
		n := int(scanRate * (scanSettle + scanListen))
		c, err := startCapture(centre*1000, scanRate, r.gain, n)
		if err != nil {
			return nil, out, err
		}
		iq := make([]byte, 2*n)
		limit := time.AfterFunc(5*time.Second, func() { c.cmd.Process.Kill() })
		got, _ := io.ReadFull(c.out, iq)
		limit.Stop()
		c.stop()
		skip := 2 * int(scanRate*scanSettle)
		if got < skip+scanRate/5 {
			return nil, out, c.failure()
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			x := iqToComplex(iq[skip : got&^1])
			at := (low - scanFirst) / bandStep
			part := out.Levels[at:min(len(out.Levels), at+scanGroup*scanStep/bandStep)] // no other capture uses it
			copy(part, bandLevels(x, scanRate, centre, out.First+at*bandStep, len(part)))
			for f := low; f < low+scanGroup*scanStep && f <= scanLast; f += scanStep {
				ch := measure(x, f, centre)
				mu.Lock()
				all = append(all, ch)
				mu.Unlock()
			}
			r.mu.Lock()
			r.scan.Done++
			r.mu.Unlock()
		})
	}
	wg.Wait()
	return pickStations(all), out, nil
}

func measure(x []complex64, freq, centre int) channel {
	y := slices.Clone(x)
	var o osc
	o.mix(y, float64(centre-freq)*1000, scanRate)
	f := fir[complex64]{h: lowpass(90000, scanRate, 128), dec: scanRate / mpxRate}
	y = f.run(y, dotC)
	var level float64
	for _, v := range y {
		level += float64(real(v)*real(v) + imag(v)*imag(v))
	}
	var d discriminator
	mpx := d.run(y, mpxRate)
	noise, pilot := noiseAndPilot(mpx)
	return channel{freq: freq, level: level / float64(len(y)), noise: noise, pilot: pilot, offset: mean(mpx)}
}

func pickStations(all []channel) []station {
	slices.SortFunc(all, func(a, b channel) int { return a.freq - b.freq })
	out := []station{}
	for i, c := range all {
		if os.Getenv("CLIAMP_FM_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "%.1f level=%.1f noise=%.1f pilot=%.1f offset=%.0f\n", float64(c.freq)/1000, 10*math.Log10(c.level), c.noise, c.pilot, c.offset)
		}
		if !c.usable() {
			continue
		}
		// A strong station also appears on the channels beside it.
		if i > 0 && all[i-1].level > c.level && all[i-1].usable() ||
			i+1 < len(all) && all[i+1].level > c.level && all[i+1].usable() {
			continue
		}
		out = append(out, station{Freq: freqName(c.freq), Noise: math.Round(c.noise*10) / 10, Stereo: c.pilot > 20})
	}
	return out
}
