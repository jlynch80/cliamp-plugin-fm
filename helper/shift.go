package main

import (
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	shiftMax    = 30 * time.Minute // sound that a session keeps
	shiftMemory = time.Minute      // without space on the disk
	shiftMargin = 2 * time.Second  // the oldest sound is overwritten soon
	// A player has this much sound in its own buffers.
	shiftLead   = 500 * time.Millisecond
	shiftRepeat = 1500 * time.Millisecond // repeat this much after a pause
)

// store is the memory or the file behind a timeline.
type store interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
}

type memory []byte

func (m memory) ReadAt(b []byte, at int64) (int, error)  { return copy(b, m[at:]), nil }
func (m memory) WriteAt(b []byte, at int64) (int, error) { return copy(m[at:], b), nil }
func (m memory) Close() error                            { return nil }

// timeline keeps the newest sound of a session in a ring. Positions are bytes
// from the start of the session. The session's mutex protects it.
type timeline struct {
	ring   store
	size   int64
	end    int64 // the live position
	frame  int64 // bytes in one sample of all channels
	second int64 // bytes in one second
	titles []titleAt
}

type titleAt struct {
	at   int64
	text string
}

func newTimeline(rate, channels int) *timeline {
	t := &timeline{frame: int64(2 * channels), second: int64(2 * channels * rate)}
	t.size = t.bytes(shiftMax)
	if f, err := shiftFile(t.size); err == nil {
		t.ring = f
		return t
	}
	return shortTimeline(rate, channels)
}

// shortTimeline keeps the sound in memory only.
func shortTimeline(rate, channels int) *timeline {
	t := &timeline{frame: int64(2 * channels), second: int64(2 * channels * rate)}
	t.size = t.bytes(shiftMemory)
	t.ring = make(memory, t.size)
	return t
}

// moveTo copies the newest sound to another timeline and closes this one.
func (t *timeline) moveTo(to *timeline) error {
	n := min(t.end, t.size, to.size)
	b, err := t.read(t.end-n, n)
	if err != nil {
		to.ring.Close()
		return err
	}
	to.end, to.titles = t.end-n, t.titles
	if err := to.write(b); err != nil {
		to.ring.Close()
		return err
	}
	t.ring.Close()
	return nil
}

// keep changes how much sound a session keeps. A watch without a listener
// must not write to the disk for days. The caller holds the mutex.
func (s *session) keep(long bool) {
	if long == s.line.long() || !s.alive() {
		return
	}
	count := channels(isWeather(s.freq))
	to := shortTimeline(s.rate, count)
	if long {
		to = newTimeline(s.rate, count)
	}
	if s.line.moveTo(to) == nil {
		s.line = to
	}
}

func (t *timeline) long() bool { return t.size > t.bytes(shiftMemory) }

// shiftFile makes a file without a name: the system deletes it when the
// program closes it or ends.
func shiftFile(size int64) (*os.File, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "cliamp-fm")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if !hasRoom(dir, size+recordRoom) {
		return nil, os.ErrInvalid
	}
	f, err := os.CreateTemp(dir, "live-")
	if err != nil {
		return nil, err
	}
	return f, os.Remove(f.Name())
}

func (t *timeline) bytes(d time.Duration) int64 {
	n := int64(d.Seconds() * float64(t.second))
	return n - n%t.frame
}

func (t *timeline) duration(n int64) time.Duration {
	return time.Duration(float64(n) / float64(t.second) * float64(time.Second))
}

func (t *timeline) write(pcm []byte) error {
	for len(pcm) > 0 {
		at := t.end % t.size
		n := min(int64(len(pcm)), t.size-at)
		if _, err := t.ring.WriteAt(pcm[:n], at); err != nil {
			return err
		}
		pcm = pcm[n:]
		t.end += n
	}
	return nil
}

func (t *timeline) read(at, n int64) ([]byte, error) {
	out := make([]byte, n)
	for b := out; len(b) > 0; {
		from := at % t.size
		k := min(int64(len(b)), t.size-from)
		if _, err := t.ring.ReadAt(b[:k], from); err != nil {
			return nil, err
		}
		b = b[k:]
		at += k
	}
	return out, nil
}

// limit moves a position into the sound that exists.
func (t *timeline) limit(at int64) int64 {
	oldest := max(0, t.end-t.size+t.bytes(shiftMargin))
	return max(oldest, min(t.end, at))
}

func (t *timeline) setTitle(text string) {
	n := len(t.titles)
	if n == 0 && text == "" || n > 0 && t.titles[n-1].text == text {
		return
	}
	t.titles = append(t.titles, titleAt{t.end, text})
	for len(t.titles) > 1 && t.titles[1].at < t.end-t.size {
		t.titles = t.titles[1:]
	}
}

func (t *timeline) title(at int64) string {
	text := ""
	for _, v := range t.titles {
		if v.at > at {
			break
		}
		text = v.text
	}
	return text
}

// player is one stream to a listener. It can be behind the live sound.
type player struct {
	at    int64
	begin time.Time
	sent  int64
}

// play adds a player. After a pause it continues at the old position.
func (s *session) play() *player {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isWeather(s.freq) {
		s.keep(true)
	}
	p := &player{at: s.line.end, begin: time.Now()}
	if s.paused {
		p.at = s.line.limit(s.pausedAt)
		s.paused = false
	}
	s.players = append(s.players, p)
	return p
}

func (s *session) endPlay(p *player) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, v := range s.players {
		if v == p {
			s.players = append(s.players[:i:i], s.players[i+1:]...)
			break
		}
	}
	// A WAV stream ends after some hours, and the player connects again. Old
	// sound continues at the same position.
	if p.sent > wavLength-s.line.second && s.line.end-p.at > s.line.second && !s.paused {
		s.paused, s.pausedAt, s.pauseTime = true, p.at, time.Now()
	}
	s.lastUse = time.Now()
}

// next returns the next sound for a player, or nil if the player must wait.
func (s *session) next(p *player) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.line
	p.at = t.limit(p.at)
	n := min(t.end-p.at, t.bytes(100*time.Millisecond))
	if n == 0 {
		return nil, nil
	}
	// Live sound has its own speed. Old sound must not fill the buffers of the
	// player, because a rewind would then have a delay.
	if t.end-p.at >= t.second && t.duration(p.sent) > time.Since(p.begin)+shiftLead {
		return nil, nil
	}
	b, err := t.read(p.at, n)
	p.at += n
	p.sent += n
	return b, err
}

// pause keeps the position for the next player.
func (s *session) pause() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.players) == 0 || s.paused {
		return
	}
	at := s.players[len(s.players)-1].at
	s.paused, s.pausedAt, s.pauseTime = true, at-s.line.bytes(shiftRepeat), time.Now()
}

// unpause forgets the position: the user stopped the radio.
func (s *session) unpause() {
	s.mu.Lock()
	s.paused = false
	s.mu.Unlock()
}

// seek moves the players and returns the new time behind the live sound.
func (s *session) seek(by time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.line
	move := func(at int64) int64 { return t.limit(at + t.bytes(by)) }
	for _, p := range s.players {
		p.at = move(p.at)
	}
	if s.paused {
		s.pausedAt = move(s.pausedAt)
	}
	return s.behind()
}

// behind needs the session's mutex.
func (s *session) behind() time.Duration {
	at := s.line.end
	if s.paused {
		at = s.pausedAt
	} else if n := len(s.players); n > 0 {
		at = s.players[n-1].at
	}
	return s.line.duration(s.line.end - s.line.limit(at))
}
