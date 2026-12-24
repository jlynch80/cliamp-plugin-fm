package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

const weatherFreq = "162.4"

type station struct {
	Name     string `json:"name,omitempty"`
	Auto     string `json:"auto,omitempty"` // name from the radio signal
	Swap     bool   `json:"swap,omitempty"` // the station sends "title - artist"
	Favorite bool   `json:"favorite,omitempty"`
	Keep     bool   `json:"keep,omitempty"` // added by the user: a scan does not remove it
}

func (s station) label() string {
	if s.Name != "" {
		return s.Name
	}
	return s.Auto
}

// stations maps a frequency in MHz, such as "96.9", to its station.
type stations map[string]station

type track struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Title    string `json:"title"`
	Album    string `json:"album"`
	Live     bool   `json:"live"`
	Stream   bool   `json:"stream"`
	Favorite bool   `json:"favorite"`
}

func khz(freq string) int {
	v, err := strconv.ParseFloat(strings.TrimSpace(freq), 64)
	if err != nil || math.IsNaN(v) || math.Abs(v) > 1000 {
		return 0
	}
	return int(math.Round(v * 1000))
}

func mhz(khz int) string { return strconv.FormatFloat(float64(khz)/1000, 'f', -1, 64) }

func isWeather(k int) bool { return k >= 162400 && k <= 162550 }

// parse returns the standard form of a frequency.
func parse(text string) (string, error) {
	text = strings.TrimSpace(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(text)), "fm"))
	k := khz(text)
	if k >= 87500 && k <= 108000 || isWeather(k) {
		return mhz(k), nil
	}
	return "", fmt.Errorf("%q is not an FM frequency. Use 87.5 to 108, for example 96.9", text)
}

// step returns the next channel of the same band.
func step(freq string, dir int) string {
	first, last, size := 87900, 107900, 200
	k := khz(freq)
	if isWeather(k) {
		first, last, size = 162400, 162550, 25
	}
	k += dir * size
	if k > last {
		k = first
	}
	if k < first {
		k = last
	}
	return mhz(k)
}

func (s stations) track(freq string) track {
	title := freq + " FM"
	if isWeather(khz(freq)) {
		title = "NOAA weather radio " + freq
	}
	if name := s[freq].label(); name != "" {
		title = name + " " + freq
	}
	return track{ID: freq, Path: prefix + freq, Title: title, Album: "FM radio", Live: true, Stream: true, Favorite: s[freq].Favorite}
}

func (s stations) list(keep func(freq string, st station) bool) []track {
	out := []track{}
	for f, st := range s {
		if keep(f, st) {
			out = append(out, s.track(f))
		}
	}
	slices.SortFunc(out, func(a, b track) int { return khz(a.ID) - khz(b.ID) })
	return out
}

func isFM(freq string, _ station) bool     { return !isWeather(khz(freq)) }
func isFavorite(_ string, st station) bool { return st.Favorite }

// merge replaces the old scan results. It keeps stations with user data.
func (s stations) merge(found []string) {
	for f, st := range s {
		if st.Name == "" && !st.Favorite && !st.Keep && !st.Swap && !slices.Contains(found, f) {
			delete(s, f)
		}
	}
	for _, f := range found {
		if _, ok := s[f]; !ok {
			s[f] = station{}
		}
	}
}

func (s stations) search(query string) []track {
	if f, err := parse(query); err == nil {
		return []track{s.track(f)}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	return s.list(func(f string, st station) bool {
		return q != "" && (strings.HasPrefix(f, q) || strings.Contains(strings.ToLower(st.label()), q))
	})
}

func (s stations) tunePath(freq, stereo string) string {
	path := "/tune?freq=" + freq
	if s[freq].Swap {
		path += "&swap=1"
	}
	if stereo == "on" || stereo == "off" {
		path += "&stereo=" + stereo
	}
	return path
}

// stereoLabel describes the stereo width in steps of 10 percent, so that small
// changes of the signal do not change the display.
func stereoLabel(width int) string {
	switch step := (width + 5) / 10 * 10; {
	case step <= 0:
		return "Mono"
	case step >= 100:
		return "Stereo"
	default:
		return fmt.Sprintf("Stereo %d%%", step)
	}
}

// formatLabel is the text for the now-playing line. cliamp permits 16 bytes
// and shows the text in capital letters.
func formatLabel(db float64, stereo int, rec bool, behind int) string {
	word, _, _ := strings.Cut(stereoLabel(stereo), " ")
	switch late := behind >= lateFrom; {
	case rec && late:
		return "REC -" + clock(behind)
	case rec: // the stereo width does not fit
		return fmt.Sprintf("REC %.0f dB %s", db, word)
	case late:
		return "-" + clock(behind) + " " + word
	}
	return fmt.Sprintf("%.0f dB %s", db, stereoLabel(stereo))
}

const (
	seekStep = 15 // seconds for one key
	lateFrom = 3  // seconds: less than this is live
)

func clock(seconds int) string { return fmt.Sprintf("%d:%02d", seconds/60, seconds%60) }

func behindText(seconds int) string {
	if seconds < lateFrom {
		return "Live"
	}
	return clock(seconds) + " behind live"
}

// parseSeek returns the seconds for the commands rewind, forward and live.
func parseSeek(name string, args []string) (int, error) {
	if name == "live" {
		return 86400, nil
	}
	n := seekStep
	if len(args) > 0 {
		var err error
		if n, err = strconv.Atoi(args[0]); err != nil || n < 1 || n > 1800 {
			return 0, fmt.Errorf("use: %s SECONDS, from 1 to 1800", name)
		}
	}
	if name == "rewind" {
		n = -n
	}
	return n, nil
}

// signalWord describes a signal strength. FM sound becomes clear at
// approximately 10 dB. Stereo needs some dB more.
func signalWord(db float64) string {
	switch {
	case db < 2:
		return "no signal"
	case db < 7:
		return "very weak"
	case db < 11:
		return "weak"
	case db < 16:
		return "fair"
	case db < 22:
		return "good"
	}
	return "very good"
}

func signalReport(freq string, db float64, stereo int) string {
	return fmt.Sprintf("%s: signal %.1f dB (%s), %s", freq, db, signalWord(db), strings.ToLower(stereoLabel(stereo)))
}

type recording struct {
	Active  bool
	File    string
	Seconds int
	Error   string
}

func (c recording) result() string {
	if c.Error != "" {
		return "Recording stopped: " + c.Error
	}
	return "Recording saved: " + c.File
}

// parseRecord returns "stop" or the number of minutes. 0 is the longest time.
// Without a word it starts a recording, or stops the active one.
func parseRecord(args []string, active bool) (string, error) {
	word := ""
	if len(args) > 0 {
		word = strings.ToLower(args[0])
	}
	switch {
	case word == "stop" || word == "" && active:
		return "stop", nil
	case word == "start" || word == "":
		return "0", nil
	}
	if n, err := strconv.Atoi(word); err != nil || n < 1 || n > 180 {
		return "", errors.New("use: record, record stop, or record MINUTES from 1 to 180")
	}
	return word, nil
}
