package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

const (
	recordMax  = 3 * time.Hour // for a forgotten recording
	recordRoom = 500 << 20     // bytes that must stay free on the disk
)

// recording saves the sound of a session to a file.
type recording struct {
	file  string
	begin time.Time
	quit  chan struct{}
	once  sync.Once
	done  chan struct{} // closed when the file is complete
	err   error         // valid after done
	end   time.Time     // valid after done
}

func (c *recording) stop() error {
	c.once.Do(func() { close(c.quit) })
	<-c.done
	return c.err
}

func (c *recording) active() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (r *radio) recording() *recording {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rec
}

// record starts a recording of the station that plays now.
func (r *radio) record(limit time.Duration) (*recording, error) {
	r.tuneMu.Lock()
	defer r.tuneMu.Unlock()
	if c := r.recording(); c != nil && c.active() {
		return nil, errors.New("a recording is in progress")
	}
	s := r.current()
	if s == nil || !s.alive() {
		return nil, errors.New("play a station first")
	}
	if limit <= 0 || limit > recordMax {
		limit = recordMax
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return nil, err
	}
	if !hasRoom(r.dir, recordRoom) {
		return nil, errors.New("the disk is almost full")
	}
	s.mu.Lock()
	name := s.name
	s.mu.Unlock()
	if isWeather(s.freq) {
		name = "NOAA"
	}
	begin := time.Now()
	title := strings.TrimSpace(fileName(name)+" "+freqName(s.freq)) + " " + begin.Format("2006-01-02 15.04.05")
	out, file, err := createSound(filepath.Join(r.dir, title), title, s.rate, channels(isWeather(s.freq)))
	if err != nil {
		return nil, err
	}
	c := &recording{file: file, begin: begin, quit: make(chan struct{}), done: make(chan struct{})}
	r.mu.Lock()
	r.rec = c
	r.mu.Unlock()
	ch := s.join() // a listener: the adapter stays in use
	go func() {
		defer func() {
			c.end = time.Now()
			close(c.done)
		}()
		defer s.leave(ch)
		c.err = c.run(s, ch, out, limit)
		if err := out.Close(); c.err == nil {
			c.err = err
		}
	}()
	return c, nil
}

func (c *recording) run(s *session, ch chan []byte, out io.Writer, limit time.Duration) error {
	end := time.After(limit)
	check := time.NewTicker(10 * time.Second)
	defer check.Stop()
	songs, size := newSongList(c.file), 0
	defer songs.close()
	second := 2 * channels(isWeather(s.freq)) * s.rate // bytes
	for {
		select {
		case pcm := <-ch:
			s.mu.Lock()
			title := s.title
			s.mu.Unlock()
			// Without a song list, the recording continues.
			if err := songs.see(title, time.Duration(size)*time.Second/time.Duration(second)); err != nil {
				fmt.Fprintln(os.Stderr, "song list:", err)
			}
			if _, err := out.Write(pcm); err != nil {
				return err
			}
			size += len(pcm)
		case <-check.C:
			if !hasRoom(filepath.Dir(c.file), recordRoom) {
				return errors.New("the disk is almost full")
			}
		case <-end:
			return nil
		case <-c.quit:
			return nil
		case <-s.done: // another station, or the adapter is gone
			return nil
		}
	}
}

func hasRoom(dir string, room int64) bool {
	var fs syscall.Statfs_t
	return syscall.Statfs(dir, &fs) != nil || int64(fs.Bavail)*int64(fs.Bsize) > room
}

// fileName keeps the safe characters of a name that came from the radio.
func fileName(s string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsDigit(c) || c == ' ' || c == '-' {
			return c
		}
		return -1
	}, s))
}

// createSound opens an MP3 file, or a WAV file if ffmpeg is not installed.
func createSound(path, title string, rate, channels int) (io.WriteCloser, string, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		path += ".wav"
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, "", err
		}
		_, err = f.Write(wavHeader(rate, channels))
		return &wavFile{File: f}, path, err
	}
	path += ".mp3"
	cmd := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin", "-n",
		"-f", "s16le", "-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(channels), "-i", "pipe:0",
		"-c:a", "libmp3lame", "-b:a", strconv.Itoa(96*channels)+"k",
		"-metadata", "title="+title, "-metadata", "album=FM radio", path)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", err
	}
	m := &mp3File{WriteCloser: in, cmd: cmd}
	cmd.Stderr = &m.text
	return m, path, cmd.Start()
}

type wavFile struct {
	*os.File
	size uint32
}

func (w *wavFile) Write(b []byte) (int, error) {
	n, err := w.File.Write(b)
	w.size += uint32(n)
	return n, err
}

// Close writes the real length into the header.
func (w *wavFile) Close() error {
	le := binary.LittleEndian
	_, err := w.File.WriteAt(le.AppendUint32(nil, w.size+36), 4)
	if _, e := w.File.WriteAt(le.AppendUint32(nil, w.size), 40); err == nil {
		err = e
	}
	if e := w.File.Close(); err == nil {
		err = e
	}
	return err
}

type mp3File struct {
	io.WriteCloser
	cmd  *exec.Cmd
	text strings.Builder
}

func (m *mp3File) Close() error {
	m.WriteCloser.Close()
	if err := m.cmd.Wait(); err != nil {
		return fmt.Errorf("ffmpeg: %s", strings.TrimSpace(m.text.String()+" "+err.Error()))
	}
	return nil
}

func recordStatus(c *recording) map[string]any {
	active, end := c.active(), time.Now()
	if !active {
		end = c.end
	}
	out := map[string]any{"active": active, "file": c.file, "seconds": int(end.Sub(c.begin).Seconds())}
	if !active && c.err != nil {
		out["error"] = c.err.Error()
	}
	return out
}
