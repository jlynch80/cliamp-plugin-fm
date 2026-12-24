package main

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]string{"96.9": "96.9", " 101.10 FM": "101.1", "162.400": "162.4", "162.55": "162.55", "108": "108",
		"": "", "60": "", "NaN": "", "1e99": "", "KXYZ": "", "200": ""} {
		if got, err := parse(in); got != want || (err != nil) != (want == "") {
			t.Errorf("parse(%q) = %q, %v", in, got, err)
		}
	}
}

func TestStep(t *testing.T) {
	for _, tt := range []struct {
		from string
		dir  int
		want string
	}{{"96.9", 1, "97.1"}, {"96.9", -1, "96.7"}, {"107.9", 1, "87.9"}, {"87.9", -1, "107.9"}, {"162.4", 1, "162.425"}, {"162.4", -1, "162.55"}} {
		if got := step(tt.from, tt.dir); got != tt.want {
			t.Errorf("step(%s, %d) = %s, want %s", tt.from, tt.dir, got, tt.want)
		}
	}
}

func TestMergeKeepsUserStations(t *testing.T) {
	s := stations{"88.1": {Auto: "KAAA"}, "90.5": {Name: "Jazz"}, "91.3": {Favorite: true}, "92.7": {Keep: true}, "96.9": {Auto: "KTST"}}
	s.merge([]string{"96.9", "101.1", "90.5"})
	want := stations{"90.5": {Name: "Jazz"}, "91.3": {Favorite: true}, "92.7": {Keep: true}, "96.9": {Auto: "KTST"}, "101.1": {}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("%v", s)
	}
}

func TestSearchAndOrder(t *testing.T) {
	s := stations{"101.1": {}, "96.9": {Name: "Jazz"}, "162.4": {Favorite: true}}
	ids := func(ts []track) (out []string) {
		for _, x := range ts {
			out = append(out, x.ID)
		}
		return
	}
	for _, tt := range []struct {
		got  []track
		want []string
	}{{s.search("jaz"), []string{"96.9"}}, {s.search("99.5"), []string{"99.5"}}, {s.search("10"), []string{"101.1"}}, {s.search(""), nil}, {s.list(isFM), []string{"96.9", "101.1"}}} {
		if !reflect.DeepEqual(ids(tt.got), tt.want) {
			t.Errorf("got %v, want %v", ids(tt.got), tt.want)
		}
	}
	if x := s.search("96.9")[0]; x.Title != "Jazz 96.9" || x.Path != "plugin://fm/96.9" || !x.Live {
		t.Errorf("%+v", x)
	}
}

func TestStereoLabel(t *testing.T) {
	for width, want := range map[int]string{0: "Mono", 4: "Mono", 5: "Stereo 10%", 73: "Stereo 70%", 94: "Stereo 90%", 95: "Stereo", 100: "Stereo"} {
		if got := stereoLabel(width); got != want {
			t.Errorf("%d: %q", width, got)
		}
	}
}

func TestSignalText(t *testing.T) {
	for db := 0.0; db <= 40; db++ {
		for width := 0; width <= 100; width++ {
			for _, rec := range []bool{false, true} {
				for _, behind := range []int{0, 9, 1800} {
					if got := formatLabel(db, width, rec, behind); len(got) > 16 {
						t.Fatalf("cliamp refuses %q", got)
					}
				}
			}
		}
	}
	if got := formatLabel(14.25, 73, false, 0); got != "14 dB Stereo 70%" {
		t.Error(got)
	}
	if got := signalReport("96.9", 14.25, 42); got != "96.9: signal 14.2 dB (fair), stereo 40%" {
		t.Error(got)
	}
}

func TestParseRecord(t *testing.T) {
	for _, tt := range []struct {
		word   string
		active bool
		want   string
	}{{"", false, "0"}, {"", true, "stop"}, {"start", false, "0"}, {"stop", false, "stop"}, {"60", false, "60"}, {"0", false, ""}, {"181", false, ""}, {"1&x=2", false, ""}} {
		args := []string{tt.word}
		if tt.word == "" {
			args = nil
		}
		if got, err := parseRecord(args, tt.active); got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("%+v: %q %v", tt, got, err)
		}
	}
	if got := formatLabel(25.8, 100, true, 2); got != "REC 26 dB Stereo" {
		t.Error(got)
	}
}

func TestSeek(t *testing.T) {
	for _, tt := range []struct {
		name, arg string
		want      int
	}{{"rewind", "", -15}, {"rewind", "60", -60}, {"forward", "", 15}, {"live", "", 86400}, {"rewind", "-5", 0}, {"forward", "x", 0}} {
		var args []string
		if tt.arg != "" {
			args = []string{tt.arg}
		}
		if got, err := parseSeek(tt.name, args); got != tt.want || (err != nil) != (tt.want == 0) {
			t.Errorf("%+v: %d %v", tt, got, err)
		}
	}
	if got := formatLabel(20, 73, false, 85); got != "-1:25 Stereo" {
		t.Error(got)
	}
	if a, b := behindText(2), behindText(85); a != "Live" || b != "1:25 behind live" {
		t.Error(a, b)
	}
}
