package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	cliamp "example.org/guest/sdk"
)

const (
	alertSeconds = 3               // between two requests
	alertLongest = 5 * time.Minute // then the music comes back without an end mark
)

var (
	alertMode  string // on, notify or off
	alertSeen  = -1   // number of the last alert that the user knows
	alertError string // the last message, to show it only once
	pause      *interruption
	seekTo     float64
)

// interruption is the music that a warning stopped.
type interruption struct {
	alert    int
	index    int // in the queue
	path     string
	position float64
	live     bool
	added    bool // the weather track is new in the queue
	begin    time.Time
}

func setting(name string) string {
	var cfg map[string]string
	if cliamp.Call("config", nil, &cfg) != nil {
		return ""
	}
	return strings.TrimSpace(cfg[name])
}

func weatherChannel() string {
	if k := khz(setting("weather")); isWeather(k) {
		return mhz(k)
	}
	return weatherFreq
}

// startAlerts continues the watch of the last cliamp session.
func startAlerts() error {
	if err := cliamp.Call("store.get", map[string]string{"key": "alerts"}, &alertMode); err != nil {
		return err
	}
	return alertTimer()
}

func alertTimer() error {
	if alertMode == "on" || alertMode == "notify" {
		return cliamp.Call("timer.every", map[string]any{"id": "alerts", "seconds": alertSeconds}, nil)
	}
	return cliamp.Call("timer.cancel", map[string]string{"id": "alerts"}, nil)
}

// pollAlerts asks for new alerts. watch keeps the adapter on the weather
// channel for some more seconds.
func pollAlerts(watch bool) error {
	path := "/alerts"
	if watch {
		path += "?watch=" + weatherChannel()
	}
	var now alertReply
	err := request("get", path, &now)
	if err == nil && watch && now.Error != "" && !now.Watching {
		err = errors.New(now.Error)
	}
	text := ""
	if err != nil {
		text = "Weather alerts: " + err.Error()
	}
	if text != alertError {
		alertError = text
		if text != "" {
			return say(text)
		}
	}
	if err != nil {
		return nil
	}
	if alertSeen < 0 || now.Last < alertSeen { // cliamp or cliamp-fm is new
		alertSeen = now.Last
	}
	for _, a := range now.Alerts {
		if a.ID <= alertSeen {
			continue
		}
		alertSeen = a.ID
		if a.concerns(setting("counties")) {
			if err := announce(a); err != nil {
				return err
			}
		}
	}
	if pause != nil {
		return resume(now.Alerts)
	}
	return nil
}

func announce(a alert) error {
	if err := cliamp.Call("ui.message", map[string]any{"text": a.text(), "seconds": 30}, nil); err != nil {
		return err
	}
	if a.Level != "test" {
		// Without a notification service the message in cliamp is sufficient.
		cliamp.Call("notify", map[string]string{"title": "NOAA: " + a.Name, "body": a.text()}, nil)
	}
	if a.Level != "warning" || alertMode != "on" {
		return nil
	}
	if pause != nil { // a second warning during the first one
		pause.alert, pause.begin = a.ID, time.Now()
		return nil
	}
	return interrupt(a)
}

type queued struct {
	Path  string
	Index int
}

func queue() (list []queued, index int, err error) {
	var q struct{ Index int }
	if err = cliamp.Call("queue.get", nil, &q); err == nil {
		err = cliamp.Call("queue.list", nil, &list)
	}
	return list, q.Index, err
}

func find(list []queued, path string) int {
	for _, t := range list {
		if t.Path == path {
			return t.Index
		}
	}
	return -1
}

// interrupt plays the weather radio, but only if music plays now.
func interrupt(a alert) error {
	var player struct {
		Status   string
		Position float64
	}
	if err := cliamp.Call("player.get", nil, &player); err != nil {
		return err
	}
	if player.Status != "playing" || isWeather(khz(playing())) {
		return nil
	}
	var now struct {
		Path string
		Live bool
	}
	if err := cliamp.Call("track.get", nil, &now); err != nil {
		return err
	}
	list, index, err := queue()
	if err != nil {
		return err
	}
	s, err := load()
	if err != nil {
		return err
	}
	freq := weatherChannel()
	p := &interruption{alert: a.ID, index: index, path: now.Path, position: player.Position, live: now.Live, begin: time.Now()}
	if i := find(list, prefix+freq); i >= 0 {
		err = cliamp.Call("ipc.queue.play", map[string]any{"index": i}, nil)
	} else {
		p.added = true
		err = cliamp.Call("ipc.queue.add", map[string]any{"tracks": []track{s.track(freq)}, "play": true}, nil)
	}
	if err == nil {
		pause = p
	}
	return err
}

// resume plays the music again after the voice message.
func resume(alerts []alert) error {
	done := time.Since(pause.begin) > alertLongest
	for _, a := range alerts {
		done = done || a.ID == pause.alert && a.Ended
	}
	weather := prefix + weatherChannel()
	var player struct{ Status string }
	if err := cliamp.Call("player.get", nil, &player); err != nil {
		return err
	}
	// The user can select other music or stop the radio. Then change nothing.
	mine := isWeather(khz(playing())) && player.Status != "stopped"
	if time.Since(pause.begin) < 10*time.Second && !mine {
		return nil // the weather radio starts
	}
	if mine && !done {
		return nil
	}
	p := pause
	pause = nil
	list, _, err := queue()
	if err != nil {
		return err
	}
	if mine && player.Status == "playing" {
		index := find(list, p.path)
		if p.index >= 0 && p.index < len(list) && list[p.index].Path == p.path {
			index = p.index
		}
		if index < 0 {
			return nil
		}
		if err := cliamp.Call("ipc.queue.play", map[string]any{"index": index}, nil); err != nil {
			return err
		}
		if !p.live && p.position > 5 {
			seekTo = p.position - 2
			if err := cliamp.Call("timer.after", map[string]any{"id": "seek", "seconds": 1.5}, nil); err != nil {
				return err
			}
		}
	} else if mine {
		return nil // paused on the weather radio
	}
	if i := find(list, weather); p.added && i >= 0 {
		return cliamp.Call("ipc.queue.remove", map[string]any{"index": i}, nil)
	}
	return nil
}

func alertCommand(args []string) (string, error) {
	word := ""
	if len(args) > 0 {
		word = strings.ToLower(args[0])
	}
	switch word {
	case "on", "notify", "off":
		alertMode, alertError, alertSeen = word, "", -1
		if err := cliamp.Call("store.set", map[string]string{"key": "alerts", "value": word}, nil); err != nil {
			return "", err
		}
		if err := alertTimer(); err != nil {
			return "", err
		}
		if word == "off" {
			return "The weather alerts are off", nil
		}
		if err := request("get", "/alerts?watch="+weatherChannel(), nil); err != nil {
			return "", err
		}
		if word == "notify" {
			return "The weather alerts are on. A warning does not interrupt the music.", nil
		}
		return "The weather alerts are on. A warning interrupts the music.", nil
	case "", "test":
	default:
		return "", errors.New("use: alerts on, notify, off or test")
	}
	var now alertReply
	if word == "test" {
		if alertMode != "on" && alertMode != "notify" {
			return "", errors.New("the weather alerts are off. Use: alerts on")
		}
		if err := request("get", "/alerts", &now); err != nil {
			return "", err
		}
		if !now.Watching {
			return "", errors.New(watchText(alertMode, now, weatherChannel()))
		}
		return "The test starts now and takes 15 seconds", request("post", "/alerts/test", nil)
	}
	if err := request("get", "/alerts", &now); err != nil {
		return "", err
	}
	out := []string{watchText(alertMode, now, weatherChannel())}
	for _, a := range now.Alerts {
		out = append(out, fmt.Sprintf("%s  counties %s", a.text(), strings.Join(a.Areas, " ")))
	}
	return strings.Join(out, "\n"), nil
}
