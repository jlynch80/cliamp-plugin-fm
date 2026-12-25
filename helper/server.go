package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	metaEvery    = 16000 // audio bytes between two stream titles
	releaseAfter = 8 * time.Second
	silenceFor   = 10 * time.Second
	wavLength    = 0x7effff00 // the longest that cliamp accepts
)

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func replyError(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func (r *radio) handler(addr string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]string{"app": "cliamp-fm", "version": version})
	})
	mux.HandleFunc("POST /tune", func(w http.ResponseWriter, q *http.Request) {
		freq, err := parseFreq(q.URL.Query().Get("freq"))
		if err == nil {
			var s *session
			if s, err = r.tune(freq); err == nil {
				s.mu.Lock()
				s.swap = q.URL.Query().Get("swap") == "1"
				switch m := q.URL.Query().Get("stereo"); m {
				case stereoOn, stereoOff:
					s.stereo = m
				default:
					s.stereo = stereoAuto
				}
				s.mu.Unlock()
			}
		}
		if err != nil {
			replyError(w, http.StatusConflict, err)
			return
		}
		reply(w, map[string]string{"freq": freqName(freq)})
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		out := map[string]any{"playing": false, "scanning": r.scanning()}
		if s := r.current(); s != nil && s.alive() {
			s.mu.Lock()
			out["playing"], out["freq"], out["title"], out["name"], out["listeners"], out["stereo"], out["signal"] = true, freqName(s.freq), s.title, s.name, len(s.listeners)+len(s.players), s.width, s.signal
			out["behind"], out["paused"] = int(s.behind().Seconds()), s.paused
			s.mu.Unlock()
		}
		if c := r.recording(); c != nil {
			out["recording"] = recordStatus(c)
		}
		reply(w, out)
	})
	// These requests do nothing if the radio is off.
	mux.HandleFunc("POST /pause", func(w http.ResponseWriter, _ *http.Request) {
		if s := r.current(); s != nil {
			s.pause()
		}
		reply(w, map[string]any{})
	})
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, _ *http.Request) {
		if s := r.current(); s != nil {
			s.unpause()
		}
		reply(w, map[string]any{})
	})
	mux.HandleFunc("POST /seek", func(w http.ResponseWriter, q *http.Request) {
		by, err := strconv.Atoi(q.URL.Query().Get("by"))
		s := r.current()
		if err != nil || s == nil || !s.alive() {
			replyError(w, http.StatusConflict, errors.New("play a station first"))
			return
		}
		by = max(-86400, min(86400, by))
		reply(w, map[string]any{"behind": int(s.seek(time.Duration(by) * time.Second).Seconds())})
	})
	mux.HandleFunc("POST /record", func(w http.ResponseWriter, q *http.Request) {
		minutes, _ := strconv.ParseFloat(q.URL.Query().Get("minutes"), 64)
		minutes = max(0, min(recordMax.Minutes(), minutes)) // 0 is the longest time
		c, err := r.record(time.Duration(minutes * float64(time.Minute)))
		if err != nil {
			replyError(w, http.StatusConflict, err)
			return
		}
		reply(w, recordStatus(c))
	})
	mux.HandleFunc("POST /record/stop", func(w http.ResponseWriter, _ *http.Request) {
		c := r.recording()
		if c == nil || !c.active() {
			replyError(w, http.StatusConflict, errors.New("no recording is in progress"))
			return
		}
		c.stop()
		reply(w, recordStatus(c))
	})
	mux.HandleFunc("POST /scan", func(w http.ResponseWriter, _ *http.Request) {
		if c := r.recording(); c != nil && c.active() {
			replyError(w, http.StatusConflict, errors.New("a recording is in progress. Stop it before you scan"))
			return
		}
		r.startScan()
		reply(w, r.scanStatus())
	})
	mux.HandleFunc("GET /scan", func(w http.ResponseWriter, _ *http.Request) { reply(w, r.scanStatus()) })
	mux.HandleFunc("GET /band", func(w http.ResponseWriter, _ *http.Request) {
		levels, freq := r.liveBand()
		out := map[string]any{"band": levels, "freq": ""}
		if freq != 0 {
			out["freq"] = freqName(freq)
		}
		reply(w, out)
	})
	mux.HandleFunc("GET /alerts", func(w http.ResponseWriter, q *http.Request) {
		if v := q.URL.Query().Get("watch"); v != "" {
			freq, err := parseFreq(v)
			if err != nil || !isWeather(freq) {
				replyError(w, http.StatusBadRequest, errors.New("the weather channel must be from 162.4 to 162.55"))
				return
			}
			r.watchWeather(freq)
		}
		reply(w, r.alertStatus())
	})
	mux.HandleFunc("POST /alerts/test", func(w http.ResponseWriter, _ *http.Request) {
		r.testAlert()
		reply(w, r.alertStatus())
	})
	mux.HandleFunc("GET /stream/{file}", r.stream)
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		// Web pages must not control the radio.
		if q.Host != addr || q.Header.Get("Origin") != "" || q.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, q)
	})
}

func wavHeader(rate, channels int) []byte {
	b := append([]byte("RIFF"), 0, 0, 0, 0x7f)
	b = append(b, "WAVEfmt "...)
	le := binary.LittleEndian
	b = le.AppendUint32(b, 16)
	b = le.AppendUint16(b, 1) // PCM
	b = le.AppendUint16(b, uint16(channels))
	b = le.AppendUint32(b, uint32(rate))
	b = le.AppendUint32(b, uint32(rate*2*channels))
	b = le.AppendUint16(b, uint16(2*channels))
	b = le.AppendUint16(b, 16)
	b = append(b, "data"...)
	return le.AppendUint32(b, wavLength)
}

// icyWriter adds stream titles between blocks of audio.
type icyWriter struct {
	w     http.ResponseWriter
	left  int
	title func() string
	sent  string
}

func (i *icyWriter) write(b []byte) error {
	for len(b) > 0 {
		n := len(b)
		if i.title != nil {
			n = min(n, i.left)
		}
		if _, err := i.w.Write(b[:n]); err != nil {
			return err
		}
		b = b[n:]
		if i.title == nil {
			continue
		}
		if i.left -= n; i.left == 0 {
			i.left = metaEvery
			meta := []byte{0}
			if t := i.title(); t != i.sent {
				i.sent = t
				text := "StreamTitle='" + strings.NewReplacer("';", "' ", "\x00", "").Replace(t) + "';"
				blocks := int(math.Ceil(float64(len(text)) / 16))
				meta = make([]byte, 1+16*blocks)
				meta[0] = byte(blocks)
				copy(meta[1:], text)
			}
			if _, err := i.w.Write(meta); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *radio) stream(w http.ResponseWriter, q *http.Request) {
	freq, err := parseFreq(strings.TrimSuffix(q.PathValue("file"), ".wav"))
	if err != nil {
		replyError(w, http.StatusNotFound, err)
		return
	}
	s := r.current()
	if s == nil || s.freq != freq || !s.alive() {
		if s, err = r.tune(freq); err != nil {
			replyError(w, http.StatusServiceUnavailable, err)
			return
		}
	}
	p := s.play()
	defer s.endPlay(p)
	out := &icyWriter{w: w, left: metaEvery}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Icy-Name", "FM "+freqName(freq))
	if q.Header.Get("Icy-Metadata") == "1" {
		w.Header().Set("Icy-Metaint", strconv.Itoa(metaEvery))
		out.title = func() string {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.line.title(p.at)
		}
	}
	rc := http.NewResponseController(w)
	send := func(b []byte) bool {
		// A player that pauses stops its reads. Then release the adapter.
		rc.SetWriteDeadline(time.Now().Add(20 * time.Second))
		return out.write(b) == nil && rc.Flush() == nil
	}
	count := channels(isWeather(freq))
	if !send(wavHeader(s.rate, count)) {
		return
	}
	for {
		pcm, err := s.next(p)
		if err != nil || pcm != nil && !send(pcm) {
			return
		}
		wait := time.Duration(0)
		if pcm == nil {
			wait = 20 * time.Millisecond
		}
		select {
		case <-time.After(wait):
		case <-s.replaced:
			// The player closes this stream when the next station starts. An
			// early end could make it reconnect and take the adapter back.
			quiet := make([]byte, s.rate/5*count)
			for end := time.Now().Add(silenceFor); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
				if !send(quiet) {
					return
				}
			}
			return
		case <-s.done:
			return
		case <-q.Context().Done():
			return
		}
	}
}

// watch frees the adapter when nobody listens. It returns when the program
// has had no work for the given time.
func (r *radio) watch(quitAfter time.Duration) {
	for range time.Tick(time.Second) {
		if s := r.current(); s != nil && (s.idle(releaseAfter) || !s.alive()) {
			r.tuneMu.Lock()
			if r.current() == s && s.alive() && s.idle(releaseAfter) && s.freq == r.watched() {
				s.mu.Lock()
				s.keep(false)
				s.mu.Unlock()
			} else if r.current() == s && (s.idle(releaseAfter) || !s.alive()) {
				r.release()
			}
			r.tuneMu.Unlock()
		}
		r.keepWatch()
		r.mu.Lock()
		quit := r.cur == nil && !r.scan.Running && time.Since(r.used) > quitAfter
		r.mu.Unlock()
		if quit {
			return
		}
	}
}
