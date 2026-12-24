package main

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The race detector makes the radio slower than real time: files are short.
var raceOn bool

// checkRecording decodes a file and looks for the tones of the test station.
func checkRecording(t *testing.T, file string, low, high float64) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(file, ".mp3") {
		if b, err = exec.Command("ffmpeg", "-loglevel", "error", "-i", file, "-f", "s16le", "-").Output(); err != nil {
			t.Fatal(err)
		}
	} else {
		if n := binary.LittleEndian.Uint32(b[40:]); int(n) != len(b)-44 {
			t.Errorf("the header has %d bytes of %d", n, len(b)-44)
		}
		b = b[44:]
	}
	var l, r []float64
	for i := 0; i+3 < len(b); i += 4 {
		l = append(l, float64(int16(binary.LittleEndian.Uint16(b[i:])))/32768)
		r = append(r, float64(int16(binary.LittleEndian.Uint16(b[i+2:])))/32768)
	}
	seconds := float64(len(l)) / 48000
	if raceOn {
		low = 1
	}
	if seconds < low || seconds > high {
		t.Fatalf("%.2f seconds", seconds)
	}
	l, r = l[len(l)-24000:], r[len(r)-24000:]
	left, _ := tone(l, 1000, 48000)
	right, _ := tone(r, 1500, 48000)
	t.Logf("%s: %.2f s, left %.2f, right %.2f", filepath.Base(file), seconds, left, right)
	if left < 0.4 || right < 0.4 {
		t.Error("the tones are not clear")
	}
}

func TestRecord(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	r, url := testRadio(t)
	r.dir = filepath.Join(t.TempDir(), "new", "FM Radio")
	if code, out := post(t, url+"/record"); code != 409 {
		t.Errorf("record without a station: %d %v", code, out)
	}
	post(t, url+"/tune?freq=96.9")
	code, out := post(t, url+"/record")
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if code, _ := post(t, url+"/record"); code != 409 {
		t.Error("a second recording started")
	}
	if code, _ := post(t, url+"/scan"); code != 409 {
		t.Error("a scan stopped the recording")
	}
	// Nobody listens: the recording must keep the adapter.
	time.Sleep(releaseAfter + 2*time.Second)
	code, out = post(t, url+"/record/stop")
	if code != 200 || out["active"] != false || out["error"] != nil {
		t.Fatalf("%d %v", code, out)
	}
	s := (releaseAfter + 2*time.Second).Seconds()
	checkRecording(t, out["file"].(string), s-0.6, s+0.6)

	// A change of station completes the file.
	_, out = post(t, url+"/record")
	time.Sleep(3 * time.Second)
	post(t, url+"/tune?freq=101.1")
	c := r.recording()
	<-c.done
	if c.err != nil {
		t.Error(c.err)
	}
	checkRecording(t, out["file"].(string), 2.4, 3.6)
}

func TestRecordWAVWithLimit(t *testing.T) {
	r, url := testRadio(t)
	r.dir = t.TempDir()
	post(t, url+"/tune?freq=96.9")
	time.Sleep(time.Second) // the stereo width needs some time
	t.Setenv("PATH", "")
	if code, out := post(t, url+"/record?minutes=0.05"); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	c := r.recording()
	select {
	case <-c.done:
	case <-time.After(6 * time.Second):
		t.Fatal("the limit does not work")
	}
	if c.err != nil || !strings.HasSuffix(c.file, ".wav") {
		t.Fatal(c.file, c.err)
	}
	checkRecording(t, c.file, 2.7, 3.3)
}

func TestFileName(t *testing.T) {
	for in, want := range map[string]string{"KTST": "KTST", "../a/b\x00": "ab", "Señal 1 ": "Señal 1", "": ""} {
		if got := fileName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestRecordTimeStops(t *testing.T) {
	c := &recording{done: make(chan struct{}), begin: time.Now().Add(-time.Hour)}
	c.end = c.begin.Add(4 * time.Second)
	if got := recordStatus(c)["seconds"].(int); got < 3600 {
		t.Errorf("active: %d", got)
	}
	close(c.done)
	if got := recordStatus(c)["seconds"]; got != 4 {
		t.Errorf("complete: %v", got)
	}
}
