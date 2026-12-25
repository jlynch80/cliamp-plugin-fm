package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// songText gives a list the texts of a station, one each second.
func songText(t *testing.T, l *songList, from, to int, text string) {
	t.Helper()
	for i := from; i < to; i++ {
		if err := l.see(text, time.Duration(i)*time.Second); err != nil {
			t.Fatal(err)
		}
	}
}

func readSongs(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSongList(t *testing.T) {
	l := newSongList(filepath.Join(t.TempDir(), "a b.mp3"))
	defer l.close()
	songText(t, l, 0, 200, "A - One")
	if got := readSongs(t, l.file); got != "   0:00  A - One\n" {
		t.Errorf("not written immediately: %q", got)
	}
	songText(t, l, 200, 205, "Short text")
	songText(t, l, 205, 222, "")
	songText(t, l, 222, 240, "The best music")
	songText(t, l, 240, 260, "A - One") // the same song after a slogan
	songText(t, l, 260, 264, "B - Two")
	songText(t, l, 264, 267, "") // bad reception
	songText(t, l, 267, 900, "B - Two")
	songText(t, l, 3725, 3740, "A - One") // the station plays it again
	want := "   0:00  A - One\n   3:42  The best music\n   4:20  B - Two\n1:02:05  A - One\n"
	if got := readSongs(t, l.file); got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
}

func TestSongListWithoutText(t *testing.T) {
	l := newSongList(filepath.Join(t.TempDir(), "a.wav"))
	songText(t, l, 0, 60, "")
	songText(t, l, 60, 65, "Short text")
	l.close()
	if _, err := os.Stat(l.file); !os.IsNotExist(err) {
		t.Errorf("a list without songs: %v", err)
	}
}

func TestSongListKeepsOldFile(t *testing.T) {
	l := newSongList(filepath.Join(t.TempDir(), "a.wav"))
	if err := os.WriteFile(l.file, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	fails := 0
	for i := range 60 {
		if l.see("A - One", time.Duration(i)*time.Second) != nil {
			fails++
		}
	}
	if got := readSongs(t, l.file); got != "mine" || fails != 1 {
		t.Errorf("%q, %d errors", got, fails)
	}
}

func TestRecordSongs(t *testing.T) {
	t.Parallel()
	r, url := testRadio(t)
	r.dir = t.TempDir()
	post(t, url+"/tune?freq=96.9")
	limit := 15 * time.Second
	if raceOn {
		limit = 2 * time.Minute
	}
	s := r.current()
	waitFor(t, "song text", limit, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.title != "" })
	_, out := post(t, url+"/record")
	file, _ := out["file"].(string)
	list := strings.TrimSuffix(file, filepath.Ext(file)) + ".txt"
	waitFor(t, "song list", limit, func() bool { b, _ := os.ReadFile(list); return len(b) > 0 })
	post(t, url+"/record/stop")
	if got := readSongs(t, list); got != "   0:00  Señorita - The Test Band\n" {
		t.Errorf("%q", got)
	}
}

func TestSongListAfterLongSilence(t *testing.T) {
	l := newSongList(filepath.Join(t.TempDir(), "a.mp3"))
	defer l.close()
	songText(t, l, 0, 60, "A - One")
	songText(t, l, 60, 900, "")
	songText(t, l, 900, 960, "A - One")
	if got, want := readSongs(t, l.file), "   0:00  A - One\n  15:00  A - One\n"; got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
}
