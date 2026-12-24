package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testRadio(t *testing.T) (*radio, string) {
	t.Helper()
	r := &radio{gain: "49.6", used: time.Now()}
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = r.handler(srv.Listener.Addr().String())
	srv.Start()
	t.Cleanup(func() {
		r.tuneMu.Lock()
		r.release()
		r.tuneMu.Unlock()
		srv.CloseClientConnections()
		srv.Close()
	})
	return r, srv.URL
}

func post(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Post(url, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// listen returns the left and the right channel. They are the same in mono.
func listen(t *testing.T, url string, seconds float64) (rate int, left, right []float64) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	head := make([]byte, 44)
	if _, err := io.ReadFull(resp.Body, head); err != nil || string(head[:4]) != "RIFF" {
		t.Fatalf("status %d, header %q, error %v", resp.StatusCode, head, err)
	}
	rate = int(binary.LittleEndian.Uint32(head[24:]))
	count := int(head[22])
	b := make([]byte, 2*count*int(seconds*float64(rate)))
	if _, err := io.ReadFull(resp.Body, b); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(b); i += 2 * count {
		sample := func(at int) float64 { return float64(int16(binary.LittleEndian.Uint16(b[at:]))) / 32768 }
		left, right = append(left, sample(i)), append(right, sample(i+2*count-2))
	}
	return rate, left, right
}

// tone returns the amplitude of one frequency, and the RMS of all the rest.
func tone(x []float64, hz, rate float64) (amp, rest float64) {
	var re, im, sum float64
	for i, v := range x {
		s, c := math.Sincos(2 * math.Pi * hz * float64(i) / rate)
		re, im, sum = re+v*c, im+v*s, sum+v*v
	}
	n := float64(len(x))
	amp = 2 * math.Hypot(re, im) / n
	return amp, math.Sqrt(max(0, sum/n-amp*amp/2))
}

func TestAudio(t *testing.T) {
	for _, tt := range []struct {
		freq    string
		rate    int
		hz, min float64
	}{
		{"96.9", 48000, 1000, 0.25},
		{"101.1", 48000, 400, 0.35},
		{"162.4", 24000, 1000, 0.2},
	} {
		t.Run(tt.freq, func(t *testing.T) {
			t.Parallel()
			_, url := testRadio(t)
			rate, x, _ := listen(t, url+"/stream/"+tt.freq+".wav", 2)
			amp, rest := tone(x[len(x)/2:], tt.hz, float64(rate))
			t.Logf("rate %d, tone %.3f, noise %.4f", rate, amp, rest)
			if rate != tt.rate || amp < tt.min || rest > amp/10 {
				t.Error("the tone is not clear")
			}
		})
	}
}

func TestScan(t *testing.T) {
	t.Parallel()
	r, url := testRadio(t)
	post(t, url+"/scan")
	if code, out := post(t, url+"/tune?freq=96.9"); code != 409 {
		t.Errorf("tune during a scan: %d %v", code, out)
	}
	for limit := time.Now().Add(40 * time.Second); r.scanning(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal("the scan is too slow")
		}
	}
	s := r.scanStatus()
	t.Logf("%+v", s)
	if s.Error != "" || s.Done != s.Total || len(s.Stations) != 2 ||
		s.Stations[0].Freq != "96.9" || !s.Stations[0].Stereo ||
		s.Stations[1].Freq != "101.1" || s.Stations[1].Stereo {
		t.Error("wrong stations")
	}
}

func TestChangeOfStation(t *testing.T) {
	t.Parallel()
	r, url := testRadio(t)
	old, err := http.Get(url + "/stream/96.9.wav")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Body.Close()
	io.ReadFull(old.Body, make([]byte, 20000))
	if code, out := post(t, url+"/tune?freq=101.1"); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	// The old stream stays open with silence, so the player does not reconnect.
	b := make([]byte, 300000)
	if _, err := io.ReadFull(old.Body, b); err != nil {
		t.Fatalf("the old stream ended early: %v", err)
	}
	if strings.Trim(string(b[len(b)-10000:]), "\x00") != "" {
		t.Error("the old stream is not silent")
	}
	if s := r.current(); s == nil || s.freq != 101100 {
		t.Error("the old stream took the adapter back")
	}
}

func TestAdapterIsFreeWithoutListeners(t *testing.T) {
	t.Parallel()
	r, url := testRadio(t)
	go r.watch(time.Hour)
	listen(t, url+"/stream/96.9.wav", 0.2)
	if r.current() == nil {
		t.Fatal("no session")
	}
	time.Sleep(releaseAfter + 2500*time.Millisecond)
	if r.current() != nil {
		t.Error("the adapter is still in use")
	}
}

func TestRequests(t *testing.T) {
	t.Parallel()
	_, url := testRadio(t)
	for _, f := range []string{"", "abc", "NaN", "60", "120", "-96.9"} {
		if code, _ := post(t, url+"/tune?freq="+f); code != 409 {
			t.Errorf("tune %q: %d", f, code)
		}
	}
	for key, value := range map[string]string{"Origin": "https://example.org", "Sec-Fetch-Site": "cross-site", "Host": "example.org"} {
		q, _ := http.NewRequest("GET", url+"/health", nil)
		q.Header.Set(key, value)
		if key == "Host" {
			q.Host = value
		}
		resp, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Errorf("%s: %d", key, resp.StatusCode)
		}
	}
}

func TestBusyAdapter(t *testing.T) {
	t.Setenv("FAKE_RTL", "busy")
	_, url := testRadio(t)
	code, out := post(t, url+"/tune?freq=96.9")
	t.Log(out)
	if msg, _ := out["error"].(string); code != 409 || !strings.Contains(msg, "adapter in use by") {
		t.Errorf("%d %v", code, out)
	}
}
