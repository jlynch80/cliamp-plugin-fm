package main

import (
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// countingRadio plays a station where each sample has its own number.
func countingRadio(t *testing.T, keep time.Duration) (*session, string) {
	t.Helper()
	line := &timeline{frame: 4, second: 4 * 48000}
	line.size = line.bytes(keep)
	line.ring = make(memory, line.size)
	s := &session{freq: 96900, rate: 48000, lastUse: time.Now(), done: make(chan struct{}),
		replaced: make(chan struct{}), listeners: map[chan []byte]bool{}, line: line}
	r := &radio{cur: s, used: time.Now()}
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = r.handler(srv.Listener.Addr().String())
	srv.Start()
	quit := make(chan struct{})
	go func() {
		n, begin := uint32(0), time.Now()
		for {
			var b []byte
			for ; float64(n) < time.Since(begin).Seconds()*48000; n++ {
				b = binary.LittleEndian.AppendUint32(b, n)
			}
			s.send(b)
			select {
			case <-quit:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() {
		close(quit)
		close(s.done)
		srv.CloseClientConnections()
		srv.Close()
	})
	return s, srv.URL
}

type counter struct {
	t    *testing.T
	body io.ReadCloser
	last uint32
	open bool
}

func openCounter(t *testing.T, url string) *counter {
	t.Helper()
	resp, err := http.Get(url + "/stream/96.9.wav")
	if err != nil {
		t.Fatal(err)
	}
	io.ReadFull(resp.Body, make([]byte, 44))
	return &counter{t: t, body: resp.Body}
}

// read reads some seconds and returns the first number and the jumps.
func (c *counter) read(seconds float64) (first uint32, jumps []float64) {
	c.t.Helper()
	b := make([]byte, 4*int(seconds*48000))
	if _, err := io.ReadFull(c.body, b); err != nil {
		c.t.Fatal(err)
	}
	first = binary.LittleEndian.Uint32(b)
	for i := 0; i < len(b); i += 4 {
		v := binary.LittleEndian.Uint32(b[i:])
		if c.open && v != c.last+1 {
			jumps = append(jumps, (float64(v)-float64(c.last)-1)/48000)
		}
		c.last, c.open = v, true
	}
	return first, jumps
}

func near(a, b, by float64) bool { return a > b-by && a < b+by }

func TestPauseAndRewind(t *testing.T) {
	t.Parallel()
	s, url := countingRadio(t, time.Minute)
	time.Sleep(3 * time.Second)
	c := openCounter(t, url)
	if _, jumps := c.read(1); jumps != nil {
		t.Fatalf("live sound has jumps: %v", jumps)
	}
	heard := c.last
	post(t, url+"/pause")
	c.body.Close()
	time.Sleep(3 * time.Second)
	if s.idle(0) {
		t.Error("the adapter is free during a pause")
	}
	c = openCounter(t, url)
	begin := time.Now()
	first, jumps := c.read(2)
	took := time.Since(begin).Seconds()
	if gap := (float64(heard) - float64(first)) / 48000; jumps != nil || !near(gap, 1.5, 0.3) {
		t.Errorf("after the pause: %.2f s repeated, jumps %v", gap, jumps)
	}
	if !near(took, 1.5, 0.4) {
		t.Errorf("2 seconds of old sound took %.2f s", took)
	}
	_, out := post(t, url+"/seek?by=-2")
	if v := out["behind"].(float64); v < 5 || v > 7 {
		t.Errorf("%v s behind", v)
	}
	if _, jumps = c.read(2); len(jumps) != 1 || !near(jumps[0], -2, 0.01) {
		t.Errorf("rewind: %v", jumps)
	}
	// Many rewinds must not make the delay longer.
	for range 6 {
		post(t, url+"/seek?by=-1")
		post(t, url+"/seek?by=1")
	}
	begin = time.Now()
	if c.read(2); time.Since(begin) < 1400*time.Millisecond {
		t.Error("the player gets too much sound in advance")
	}
	post(t, url+"/seek?by=1")
	if _, jumps = c.read(2); len(jumps) != 1 || !near(jumps[0], 1, 0.01) {
		t.Errorf("forward: %v", jumps)
	}
	_, out = post(t, url+"/seek?by=9999")
	if out["behind"] != 0.0 {
		t.Errorf("live: %v", out)
	}
	c.read(2)
	if _, jumps = c.read(1); jumps != nil {
		t.Errorf("live again: %v", jumps)
	}
	// Stop: the next start is live, and the adapter is free.
	post(t, url+"/pause")
	post(t, url+"/stop")
	c.body.Close()
	time.Sleep(500 * time.Millisecond)
	if !s.idle(0) {
		t.Error("the adapter is not free after a stop")
	}
}

func TestOldestSound(t *testing.T) {
	t.Parallel()
	_, url := countingRadio(t, 5*time.Second)
	c := openCounter(t, url)
	c.read(6.5) // the ring starts again
	_, out := post(t, url+"/seek?by=-600")
	if v := out["behind"].(float64); v < 2 || v > 3 {
		t.Errorf("%v s behind", v)
	}
	_, jumps := c.read(3)
	if len(jumps) != 1 || jumps[0] > -2 {
		t.Errorf("%v", jumps)
	}
}

func TestTitlesOfOldSound(t *testing.T) {
	l := &timeline{frame: 4, second: 400, size: 4000, ring: make(memory, 4000)}
	for _, v := range []string{"", "A", "A", "B"} {
		l.setTitle(v)
		l.write(make([]byte, 400))
	}
	for at, want := range map[int64]string{0: "", 399: "", 400: "A", 1100: "A", 1200: "B", 1600: "B"} {
		if got := l.title(at); got != want {
			t.Errorf("%d: %q", at, got)
		}
	}
}
