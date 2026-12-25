package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	songSettle = 10 * time.Second // a shorter text is not a song
	songAgain  = 10 * time.Minute // a song that comes back later was played again
)

// songList writes the song texts of a recording to a text file beside it.
type songList struct {
	file string
	out  *os.File // nil before the first song
	bad  bool     // a write failed
	text string   // the newest text
	at   time.Duration
	seen map[string]time.Duration // when each text in the file was last on the air
}

func newSongList(sound string) *songList {
	return &songList{file: strings.TrimSuffix(sound, filepath.Ext(sound)) + ".txt", seen: map[string]time.Duration{}}
}

// see takes the text at a position of the recording. It returns an error one
// time only, and then writes nothing more.
func (l *songList) see(text string, at time.Duration) error {
	if text == "" || l.bad { // bad reception does not end a song
		return nil
	}
	last, listed := l.seen[text]
	if text != l.text || listed && at-last >= songAgain && l.at <= last {
		l.text, l.at = text, at
	}
	if listed && at-last < songAgain {
		l.seen[text] = at
		return nil
	}
	if at-l.at < songSettle {
		return nil
	}
	l.seen[text] = at
	err := l.add(fmt.Sprintf("%7s  %s\n", songTime(l.at), text))
	l.bad = err != nil
	return err
}

func (l *songList) add(line string) error {
	if l.out == nil {
		f, err := os.OpenFile(l.file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		l.out = f
	}
	_, err := l.out.WriteString(line)
	return err
}

func (l *songList) close() {
	if l.out != nil {
		l.out.Close()
	}
}

func songTime(d time.Duration) string {
	s := int(d.Seconds())
	if s < 3600 {
		return fmt.Sprintf("%d:%02d", s/60, s%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}
