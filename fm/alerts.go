package main

import "strings"

type alert struct {
	ID                        int
	Event, Name, Level, Clock string
	Areas                     []string
	Ended                     bool
}

func (a alert) text() string { return strings.ToUpper(a.Name) + " until " + a.Clock }

// concerns checks the counties of an alert. A code is PSSCCC: part of the
// county, state, county. The county 000 is the complete state.
func (a alert) concerns(counties string) bool {
	codes := strings.FieldsFunc(counties, func(r rune) bool { return r < '0' || r > '9' })
	if len(codes) == 0 {
		return true
	}
	for _, area := range a.Areas {
		if len(area) != 6 {
			return true
		}
		area = area[1:]
		for _, c := range codes {
			if len(c) == 6 {
				c = c[1:]
			}
			if area == "00000" || area == c || len(c) == 5 && area[2:] == "000" && area[:2] == c[:2] {
				return true
			}
		}
	}
	return false
}

// watchText explains if cliamp hears the weather station now.
func watchText(mode string, now alertReply, channel string) string {
	switch {
	case mode != "on" && mode != "notify":
		return "The weather alerts are off"
	case now.Watching:
		return "The weather alerts are on. The adapter listens to " + channel
	case now.Error != "":
		return "The weather alerts do not work now: " + now.Error
	case now.Tuned != "":
		return "The weather alerts wait, because the adapter plays " + now.Tuned
	}
	return "The weather alerts are on. The adapter starts"
}

type alertReply struct {
	Alerts   []alert
	Last     int
	Watching bool
	Tuned    string // station that uses the adapter
	Error    string
}
