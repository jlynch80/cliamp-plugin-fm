package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newTestRadio(t *testing.T) (*radio, string) {
	t.Helper()
	r := &radio{gain: "0", dir: t.TempDir(), used: time.Now()}
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = r.handler(srv.Listener.Addr().String())
	srv.Start()
	go r.watch(time.Hour)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
		r.tuneMu.Lock()
		r.release()
		r.mu.Lock()
		r.scan.Running = true // no new watch
		r.mu.Unlock()
		r.tuneMu.Unlock()
	})
	return r, srv.URL
}

func (r *radio) state() (freq int, long bool) {
	s := r.current()
	if s == nil {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.freq, s.line.long()
}

func waitFor(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("no %s after %v", what, limit)
}

// The complete way: the watch tunes the adapter and finds an alert.
func TestWatchFindsAlert(t *testing.T) {
	t.Setenv("FAKE_ALERT", "2")
	r, _ := newTestRadio(t)
	lease := func() { r.watchWeather(162400) }
	lease()
	waitFor(t, "alert", 12*time.Second, func() bool { lease(); return r.alertStatus()["last"] == 1 })
	a := r.alertStatus()["alerts"].([]alert)[0]
	if a.Name != "Tornado warning" || a.Level != levelWarning || a.Ended || time.Until(a.Until) < 40*time.Minute {
		t.Errorf("%+v", a)
	}
	if _, long := r.state(); long {
		t.Error("a watch writes to the disk")
	}
	waitFor(t, "end", 15*time.Second, func() bool { lease(); return r.alertStatus()["alerts"].([]alert)[0].Ended })
	if r.alertStatus()["last"] != 1 {
		t.Error("more than 1 alert")
	}
}

// FM has priority, and the watch comes back after it.
func TestWatchAndFM(t *testing.T) {
	t.Parallel()
	r, url := newTestRadio(t)
	lease := func() { r.watchWeather(162400) }
	is := func(want int) func() bool {
		return func() bool { lease(); f, _ := r.state(); return f == want }
	}
	waitFor(t, "watch", 5*time.Second, is(162400))
	resp, err := http.Get(url + "/stream/162.4.wav")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "long buffer", 3*time.Second, func() bool { _, long := r.state(); return long })
	resp.Body.Close()
	waitFor(t, "short buffer", releaseAfter+4*time.Second, func() bool { lease(); f, long := r.state(); return f == 162400 && !long })
	post(t, url+"/tune?freq=96.9")
	time.Sleep(2 * time.Second)
	if !is(96900)() {
		t.Error("the watch took the adapter from FM")
	}
	waitFor(t, "watch after FM", releaseAfter+5*time.Second, is(162400))
	r.mu.Lock()
	r.alerts.until = time.Now() // the plugin is gone
	r.mu.Unlock()
	waitFor(t, "free adapter", releaseAfter+4*time.Second, func() bool { f, _ := r.state(); return f == 0 })
}

func TestRepeatedAlert(t *testing.T) {
	r := &radio{}
	r.addAlert(testHeader)
	r.endAlert()
	r.addAlert(testHeader)
	r.addAlert("ZCZC-broken")
	if r.alerts.last != 1 || r.alerts.list[0].Ended {
		t.Errorf("%+v", r.alerts)
	}
	for range 30 {
		r.testAlert()
	}
	if got := len(r.alerts.list); got > alertsKept {
		t.Errorf("%d alerts kept", got)
	}
}

func TestMoveTimeline(t *testing.T) {
	a := shortTimeline(1000, 1)
	for i := range 90 {
		b := make([]byte, 2000)
		for k := range b {
			b[k] = byte(i)
		}
		a.write(b)
	}
	b := &timeline{frame: 2, second: 2000, size: 400000, ring: make(memory, 400000)}
	if err := a.moveTo(b); err != nil || b.end != 180000 {
		t.Fatal(err, b.end)
	}
	for _, at := range []int64{62000, 100000, 179998} {
		if got, _ := b.read(at, 2); got[0] != byte(at/2000) {
			t.Errorf("%d: %d", at, got[0])
		}
	}
}
