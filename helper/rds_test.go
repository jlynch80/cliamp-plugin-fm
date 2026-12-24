package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCallSign(t *testing.T) {
	for pi, want := range map[uint16]string{0x1000: "KAAA", 21671: "KZZZ", 21672: "WAAA", 39247: "WZZZ", testPI: "KTST", 0: "", 0xFFFF: ""} {
		if got := callSign(pi); got != want {
			t.Errorf("callSign(%#x) = %q, want %q", pi, got, want)
		}
	}
}

// TestRDSSignal decodes 15 seconds of radio at different signal levels.
func TestRDSSignal(t *testing.T) {
	for _, amp := range []string{"40", "14", "9"} {
		t.Run(amp, func(t *testing.T) {
			t.Parallel()
			exe, _ := os.Executable()
			cmd := exec.Command(exe, "-f", "97140000", "-s", "960000", "-n", "14400000")
			cmd.Env = append(os.Environ(), "FAKE_RTL=ok", "FAKE_AMP="+amp)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Wait()
			r, d := newReceiver(false), newRDS()
			buf := make([]byte, 96000)
			textAt, nameAt, seconds := 0.0, 0.0, 0.0
			for {
				if _, err := io.ReadFull(out, buf); err != nil {
					break
				}
				seconds += 0.05
				_, mpx := r.process(buf)
				d.run(mpx)
				if textAt == 0 && d.blocks.info.text != "" {
					textAt = seconds
				}
				if nameAt == 0 && d.blocks.info.name != "" {
					nameAt = seconds
				}
			}
			n := d.blocks.info
			t.Logf("text %q after %.1f s, name %q after %.1f s, call sign %s, score %.1f", n.text, textAt, n.name, nameAt, callSign(n.pi), d.blocks.score[d.blocks.start])
			if amp == "9" { // too weak for data: empty is correct, wrong text is not
				if n.text != "" && n.text != "Señorita - The Test Band" || n.name != "" && n.name != "TESTROCK" {
					t.Error("false RDS data")
				}
				return
			}
			if n.text != "Señorita - The Test Band" || n.name != "TESTROCK" || n.pi != testPI {
				t.Error("wrong RDS data")
			}
		})
	}
}

func TestTitleInStream(t *testing.T) {
	t.Parallel()
	_, url := testRadio(t)
	q, _ := http.NewRequest("GET", url+"/stream/96.9.wav", nil)
	q.Header.Set("Icy-MetaData", "1")
	resp, err := http.DefaultClient.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Icy-Metaint") != "16000" {
		t.Fatal(resp.Header)
	}
	for limit := time.Now().Add(15 * time.Second); time.Now().Before(limit); {
		if _, err := io.CopyN(io.Discard, resp.Body, 16000); err != nil {
			t.Fatal(err)
		}
		size := []byte{0}
		io.ReadFull(resp.Body, size)
		meta := make([]byte, 16*int(size[0]))
		io.ReadFull(resp.Body, meta)
		if len(meta) > 0 {
			if got := strings.TrimRight(string(meta), "\x00"); got != "StreamTitle='Señorita - The Test Band';" {
				t.Errorf("%q", got)
			}
			s, err := http.Get(url + "/status")
			if err != nil {
				t.Fatal(err)
			}
			defer s.Body.Close()
			var status map[string]any
			json.NewDecoder(s.Body).Decode(&status)
			if status["title"] != "Señorita - The Test Band" || status["name"] == "" {
				t.Error(status)
			}
			return
		}
	}
	t.Error("no title")
}

func TestTextTags(t *testing.T) {
	n := rdsInfo{text: "Maggie May - Rod Stewart"}
	block := func(v uint16) rdsBlock { return rdsBlock{data: v, ok: true, exact: true} }
	n.group([4]rdsBlock{{}, block(3<<12 | 22), block(0), block(0x4BD7)})
	// title: type 1, start 0, 10 characters. artist: type 4, start 13, 11 characters.
	n.group([4]rdsBlock{{}, block(11<<12 | 8), block(1<<13 | 0<<7 | 9<<1), block(4<<11 | 13<<5 | 10)})
	if got := n.song(true); got != "Rod Stewart - Maggie May" {
		t.Errorf("%q", got)
	}
	n.group([4]rdsBlock{{}, block(11<<12 | 8), block(1<<13 | 60<<7 | 63<<1), block(4<<11 | 63<<5 | 31)}) // outside the text
	if got := n.song(true); got != "Rod Stewart - Maggie May" {
		t.Errorf("%q", got)
	}
}

func TestSwap(t *testing.T) {
	for text, want := range map[string]string{"Emmanuel - Love & The Outcome": "Love & The Outcome - Emmanuel", "KTST 96.9": "KTST 96.9", "": ""} {
		n := rdsInfo{text: text}
		if got := n.song(true); got != want || n.song(false) != text {
			t.Errorf("%q", got)
		}
	}
}
