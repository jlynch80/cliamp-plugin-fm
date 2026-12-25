// The FM Radio plugin lists stations in cliamp. The cliamp-fm program reads
// the USB adapter, because a plugin has no access to USB devices.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	cliamp "example.org/guest/sdk"
)

const (
	address = "127.0.0.1:8697"
	server  = "http://" + address
	// cliamp stops a provider request after 30 seconds.
	scanPolls = 50
)

// pending is the frequency that the keys selected but did not start yet.
var pending string

var ticks int

func main() {}

func init() { cliamp.Handle = handle }

func handle(method string, params json.RawMessage) (any, error) {
	switch method {
	case "key":
		return nil, key(params)
	case "playback.stop", "app.quit":
		return nil, tell("/stop")
	case "playback.state": // on a change, and once each second while music plays
		var now struct{ Status string }
		if err := json.Unmarshal(params, &now); err != nil {
			return nil, err
		}
		if now.Status == "paused" {
			if playing() == "" {
				return nil, nil
			}
			return nil, tell("/pause")
		}
		if ticks++; ticks%2 == 0 {
			return nil, follow()
		}
		return nil, nil
	case "vis.init":
		return nil, showBand()
	case "vis.destroy":
		return nil, hideBand()
	case "app.start":
		return nil, startAlerts()
	case "timer":
		var t struct{ ID string }
		if err := json.Unmarshal(params, &t); err != nil {
			return nil, err
		}
		if t.ID == "band" {
			return nil, followBand()
		}
		if t.ID == "alerts" {
			return nil, pollAlerts(true)
		}
		if t.ID == "seek" {
			return nil, cliamp.Call("ipc.player.seek", map[string]any{"position": seekTo}, nil)
		}
		if f := pending; f != "" {
			pending = ""
			return nil, tune(f)
		}
		return nil, nil
	}
	if name, ok := strings.CutPrefix(method, "command."); ok {
		var args []string
		if err := json.Unmarshal(params, &args); err != nil && name != "ping" {
			return nil, err
		}
		return command(name, args)
	}
	if strings.HasPrefix(method, "provider.") {
		return provide(method, params)
	}
	return nil, nil // for example exec.exit
}

func load() (stations, error) {
	s := stations{}
	err := cliamp.Call("store.get", map[string]string{"key": "stations"}, &s)
	if s == nil {
		s = stations{}
	}
	return s, err
}

func save(s stations) error {
	return cliamp.Call("store.set", map[string]any{"key": "stations", "value": s}, nil)
}

func provide(method string, params json.RawMessage) (any, error) {
	var p struct {
		ID, Query string
		Favorite  bool
		Track     struct{ Path string }
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	s, err := load()
	if err != nil {
		return nil, err
	}
	switch method {
	case "provider.playlists":
		type row = map[string]any
		var rows []row
		if n := len(s.list(isFavorite)); n > 0 {
			rows = append(rows, row{"id": "favorites", "name": "Favorites", "trackCount": n})
		}
		if n := len(s.list(isFM)); n > 0 {
			rows = append(rows, row{"id": "stations", "name": "FM stations", "trackCount": n})
		}
		return append(rows,
			row{"id": "weather", "name": "NOAA weather radio", "trackCount": 1},
			row{"id": "scan", "name": "Scan for stations (stops the radio)"}), nil
	case "provider.tracks":
		switch p.ID {
		case "favorites":
			return s.list(isFavorite), nil
		case "stations":
			return s.list(isFM), nil
		case "weather":
			return []track{s.track(weatherChannel())}, nil
		case "scan":
			return scan(s)
		}
		return nil, errors.New("unknown list")
	case "provider.search":
		return s.search(p.Query), nil
	case "provider.resolve":
		f, err := parse(p.ID)
		if err != nil {
			return nil, err
		}
		if err := request("post", s.tunePath(f, stereoMode()), nil); err != nil {
			return nil, err
		}
		return map[string]string{"url": server + "/stream/" + f + ".wav"}, nil
	case "provider.favorite":
		f, err := parse(strings.TrimPrefix(p.Track.Path, prefix))
		if err != nil {
			return nil, err
		}
		st := s[f]
		st.Favorite, st.Keep = p.Favorite, true
		s[f] = st
		return nil, save(s)
	}
	return nil, errors.New("unknown method")
}

func scan(s stations) (any, error) {
	if playing() != "" {
		if err := cliamp.Call("player.stop", nil, nil); err != nil {
			return nil, err
		}
	}
	if err := request("post", "/scan", nil); err != nil {
		return nil, err
	}
	for range scanPolls {
		var state struct {
			Running  bool
			Error    string
			Stations []struct{ Freq string }
			Band     band
		}
		if err := request("get", "/scan", &state); err != nil {
			return nil, err
		}
		if state.Running {
			if err := cliamp.Call("sleep", map[string]float64{"seconds": 0.5}, nil); err != nil {
				return nil, err
			}
			continue
		}
		if state.Error != "" {
			return nil, errors.New(state.Error)
		}
		var found []string
		for _, x := range state.Stations {
			found = append(found, x.Freq)
		}
		if len(found) == 0 {
			return nil, errors.New("the scan found no stations. Move the antenna and try again")
		}
		s.merge(found)
		view.names = s
		if err := saveBand(state.Band); err != nil {
			return nil, err
		}
		return s.list(isFM), save(s)
	}
	return nil, errors.New("the scan is slow. Wait some seconds and try again")
}

// request calls the cliamp-fm program and starts it if necessary.
func request(method, path string, out any) error {
	var reply struct {
		Status int
		Body   string
	}
	send := func() error {
		return cliamp.Call("http."+method, map[string]string{"url": server + path}, &reply)
	}
	err := send()
	if err != nil && strings.Contains(err.Error(), "blocked request") {
		return errors.New(`add allowed_private_addresses = ["` + address + `"] to [plugins] in config.toml and restart cliamp`)
	}
	if err != nil && strings.Contains(err.Error(), "refused") {
		if err := start(); err != nil {
			return err
		}
		for range 30 {
			if err = send(); err == nil || !strings.Contains(err.Error(), "refused") {
				break
			}
			if err := cliamp.Call("sleep", map[string]float64{"seconds": 0.1}, nil); err != nil {
				return err
			}
		}
	}
	if err != nil {
		return fmt.Errorf("cliamp-fm does not answer: %w", err)
	}
	if reply.Status == 404 { // a program from before an update
		return errors.New("cliamp-fm is an old version. Run: pkill cliamp-fm")
	}
	if reply.Status != 200 {
		var failed struct{ Error string }
		if json.Unmarshal([]byte(reply.Body), &failed) == nil && failed.Error != "" {
			return errors.New(failed.Error)
		}
		return fmt.Errorf("cliamp-fm status %d", reply.Status)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(reply.Body), out)
}

// stereoMode returns the stereo setting: auto, on or off.
func stereoMode() string {
	var cfg map[string]string
	if cliamp.Call("config", nil, &cfg) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(cfg["stereo"]))
}

func start() error {
	var cfg map[string]string
	if err := cliamp.Call("config", nil, &cfg); err != nil {
		return err
	}
	args := []string{"-addr", address}
	if khz(cfg["gain"]) > 0 {
		args = append(args, "-gain", cfg["gain"])
	}
	if dir := strings.TrimSpace(cfg["recordings"]); dir != "" {
		args = append(args, "-recordings", dir)
	}
	err := cliamp.Call("exec.run", map[string]any{"binary": "cliamp-fm", "args": append(args, "start"), "timeout": 10}, nil)
	if err != nil && strings.Contains(err.Error(), "allowlist") {
		return errors.New(`add allowed_binaries = "cliamp-fm" to [plugins] in config.toml and restart cliamp`)
	}
	return err
}

// playing returns the frequency of the current track, or "" for other music.
func playing() string {
	var t struct{ Path string }
	if cliamp.Call("track.get", nil, &t) != nil {
		return ""
	}
	f, ok := strings.CutPrefix(t.Path, prefix)
	if !ok {
		return ""
	}
	return f
}

type radioStatus struct {
	Freq, Name string
	Stereo     int     // width in percent
	Signal     float64 // in dB
	Behind     int     // seconds behind the live sound
	Recording  recording
}

// tell sends a request that has no effect if cliamp-fm does not run.
func tell(path string) error {
	var reply struct{ Status int }
	cliamp.Call("http.post", map[string]string{"url": server + path}, &reply)
	return nil
}

// seek moves in the sound of the last 30 minutes.
func seek(seconds int) (string, error) {
	if playing() == "" {
		return "", errors.New("play an FM station first")
	}
	var now struct{ Behind int }
	if err := request("post", fmt.Sprintf("/seek?by=%d", seconds), &now); err != nil {
		return "", err
	}
	return behindText(now.Behind), nil
}

// status asks the running cliamp-fm. It does not start the program.
func status() (now radioStatus, ok bool) {
	var reply struct {
		Status int
		Body   string
	}
	err := cliamp.Call("http.get", map[string]string{"url": server + "/status"}, &reply)
	ok = err == nil && reply.Status == 200 && json.Unmarshal([]byte(reply.Body), &now) == nil
	return now, ok
}

// follow shows the signal strength and the stereo width, and saves the
// station name from the radio signal.
func follow() error {
	f := playing()
	if f == "" {
		return nil
	}
	now, ok := status()
	if !ok {
		return nil // the radio stopped a moment ago
	}
	if err := followRecording(now.Recording); err != nil {
		return err
	}
	if now.Freq != f {
		return nil
	}
	if isWeather(khz(f)) && alertMode != "on" && alertMode != "notify" {
		if err := pollAlerts(false); err != nil {
			return err
		}
	}
	format := map[string]any{"codec": formatLabel(now.Signal, now.Stereo, now.Recording.Active, now.Behind), "sample_rate": 48000}
	if isWeather(khz(f)) {
		format["sample_rate"] = 24000
	}
	if err := cliamp.Call("player.set_stream_format", format, nil); err != nil {
		return err
	}
	s, err := load()
	if err != nil {
		return err
	}
	st, listed := s[f]
	if !listed || now.Name == "" || now.Name == st.Auto {
		return nil
	}
	st.Auto = now.Name
	s[f] = st
	return save(s)
}

func say(text string) error {
	return cliamp.Call("ui.message", map[string]string{"text": text}, nil)
}

// recordingFile is the recording that follow saw last.
var recordingFile string

// record starts or stops a recording. args can have a number of minutes, or
// the word start or stop.
func record(args []string) (string, error) {
	now, _ := status()
	how, err := parseRecord(args, now.Recording.Active)
	if err != nil {
		return "", err
	}
	var c recording
	if how == "stop" {
		if err := request("post", "/record/stop", &c); err != nil {
			return "", err
		}
		recordingFile = ""
		return c.result(), nil
	}
	if err := request("post", "/record?minutes="+how, &c); err != nil {
		return "", err
	}
	recordingFile = c.File
	return "Recording to " + c.File, nil
}

// followRecording tells the user that a recording stopped by itself.
func followRecording(c recording) error {
	if c.Active {
		recordingFile = c.File
		return nil
	}
	if recordingFile == "" {
		return nil
	}
	recordingFile = ""
	return say(c.result())
}

// key changes the frequency or starts a recording. It waits a moment, so that you can press the key
// some times before the radio tunes.
func key(params json.RawMessage) error {
	var p struct{ Key string }
	if err := json.Unmarshal(params, &p); err != nil {
		return err
	}
	if p.Key == "alt+s" {
		text, err := record(nil)
		if err != nil {
			text = "Recording: " + err.Error()
		}
		return say(text)
	}
	if p.Key == "alt+left" || p.Key == "alt+right" {
		by := seekStep
		if p.Key == "alt+left" {
			by = -seekStep
		}
		text, err := seek(by)
		if err != nil {
			text = err.Error()
		}
		return say(text)
	}
	from := pending
	if from == "" {
		from = playing()
	}
	if from == "" {
		return say("Play an FM station first")
	}
	dir := 1
	if p.Key == "alt+down" {
		dir = -1
	}
	pending = step(from, dir)
	if err := say("FM " + pending); err != nil {
		return err
	}
	return cliamp.Call("timer.after", map[string]any{"id": "tune", "seconds": 0.5}, nil)
}

// tune plays a frequency. It replaces the current FM track in the queue.
func tune(freq string) error {
	s, err := load()
	if err != nil {
		return err
	}
	old := playing()
	if old == freq {
		return nil
	}
	var q struct{ Count, Index int }
	if err := cliamp.Call("queue.get", nil, &q); err != nil {
		return err
	}
	type args = map[string]any
	var queue []struct {
		Path  string
		Index int
	}
	if err := cliamp.Call("queue.list", nil, &queue); err != nil {
		return err
	}
	for _, t := range queue {
		if t.Path == prefix+freq {
			return cliamp.Call("ipc.queue.play", args{"index": t.Index}, nil)
		}
	}
	// queue.add would lose the live mark of the track.
	if err := cliamp.Call("ipc.queue.add", args{"tracks": []track{s.track(freq)}, "play": true}, nil); err != nil {
		return err
	}
	if _, saved := s[old]; saved || old == "" || q.Index < 0 || q.Index >= q.Count {
		return nil
	}
	// The new track is the last one. Put it in the place of the old one.
	if err := cliamp.Call("ipc.queue.remove", args{"index": q.Index}, nil); err != nil || q.Index == q.Count-1 {
		return err
	}
	return cliamp.Call("ipc.queue.move", args{"from": q.Count - 1, "to": q.Index}, nil)
}

func command(name string, args []string) (any, error) {
	if name == "ping" {
		return "pong", nil
	}
	s, err := load()
	if err != nil {
		return nil, err
	}
	if name == "alerts" {
		return alertCommand(args)
	}
	if name == "signal" {
		now, ok := status()
		if !ok || now.Freq == "" {
			return "The radio is off. Play a station first.", nil
		}
		return signalReport(now.Freq, now.Signal, now.Stereo), nil
	}
	if name == "rewind" || name == "forward" || name == "live" {
		by, err := parseSeek(name, args)
		if err != nil {
			return nil, err
		}
		return seek(by)
	}
	if name == "record" {
		return record(args)
	}
	if name == "stations" {
		var out []string
		for _, t := range s.list(isFM) {
			line := t.Title
			if t.Favorite {
				line += " (favorite)"
			}
			out = append(out, line)
		}
		if len(out) == 0 {
			return "No stations. Select Scan for stations in cliamp.", nil
		}
		return strings.Join(out, "\n"), nil
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("use: cliamp plugins call fm %s FREQUENCY", name)
	}
	f, err := parse(args[0])
	if err != nil {
		return nil, err
	}
	st := s[f]
	switch name {
	case "tune":
		return "Tuned to " + f, tune(f)
	case "add", "name":
		st.Keep = true
		if len(args) > 1 || name == "name" {
			st.Name = strings.TrimSpace(strings.Join(args[1:], " "))
		}
		s[f] = st
		return "Saved " + s.track(f).Title, save(s)
	case "swap":
		st.Swap = !st.Swap
		s[f] = st
		if err := save(s); err != nil {
			return nil, err
		}
		if playing() == f {
			if err := request("post", s.tunePath(f, stereoMode()), nil); err != nil {
				return nil, err
			}
		}
		if st.Swap {
			return "The song text of " + f + " is now read as title - artist", nil
		}
		return "The song text of " + f + " is now read as artist - title", nil
	case "remove":
		delete(s, f)
		return "Removed " + f, save(s)
	}
	return nil, errors.New("unknown command")
}
