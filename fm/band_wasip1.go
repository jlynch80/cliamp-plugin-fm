package main

import (
	"encoding/binary"
	"encoding/json"
	"time"

	cliamp "example.org/guest/sdk"
)

const bandSeconds = 0.2 // between two live requests

var (
	view      bandView
	bandTicks int
	bandQuiet bool // cliamp-fm does not play a station
	drawn     []byte
	drawnSize [2]int
	drawnAt   time.Time
)

func init() { cliamp.Render = render }

// render draws 10 times a second. cliamp asks more often, but each new frame
// costs processor time in cliamp and in the terminal.
func render(f cliamp.Frame) []byte {
	size := [2]int{f.Rows, f.Cols}
	if size == drawnSize && time.Since(drawnAt) < 95*time.Millisecond {
		return drawn
	}
	out := make([]byte, 1, 1+6*f.Rows*f.Cols)
	out[0] = 0xff
	for _, c := range view.draw(f.Rows, f.Cols) {
		out = binary.LittleEndian.AppendUint32(out, uint32(c.r)|cliamp.DefaultBG)
		out = append(out, c.color, 0)
	}
	drawn, drawnSize, drawnAt = out, size, time.Now()
	return out
}

// showBand starts the live requests when the user selects the display.
func showBand() error {
	if err := loadBand(); err != nil {
		return err
	}
	bandTicks = 0
	return cliamp.Call("timer.every", map[string]any{"id": "band", "seconds": bandSeconds}, nil)
}

func hideBand() error { return cliamp.Call("timer.cancel", map[string]string{"id": "band"}, nil) }

func loadBand() error {
	s, err := load()
	if err != nil {
		return err
	}
	view.names = s
	return cliamp.Call("store.get", map[string]string{"key": "band"}, &view.scan)
}

func saveBand(b band) error {
	if b.First != bandLow || b.Step != bandSize || len(b.Levels) == 0 {
		return nil // from an old cliamp-fm
	}
	view.scan = b.Levels
	return cliamp.Call("store.set", map[string]any{"key": "band", "value": b.Levels}, nil)
}

// followBand asks for the live levels. It does not start cliamp-fm.
func followBand() error {
	bandTicks++
	if bandTicks%25 == 0 { // a new name or station
		s, err := load()
		if err != nil {
			return err
		}
		view.names = s
	}
	if bandQuiet && bandTicks%10 != 0 {
		return nil
	}
	var reply struct {
		Status int
		Body   string
	}
	var now struct {
		Freq string
		Band band
	}
	err := cliamp.Call("http.get", map[string]string{"url": server + "/band"}, &reply)
	ok := err == nil && reply.Status == 200 && json.Unmarshal([]byte(reply.Body), &now) == nil
	bandQuiet = !ok || now.Freq == ""
	view.tuned, view.live = now.Freq, now.Band
	return nil
}
