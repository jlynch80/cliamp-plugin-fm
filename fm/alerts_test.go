package main

import "testing"

func TestConcerns(t *testing.T) {
	a := alert{Areas: []string{"040109", "140027"}}
	for counties, want := range map[string]bool{"": true, "040109": true, "40109": true, "40027, 40999": true, "048001": false, "12109": false} {
		if got := a.concerns(counties); got != want {
			t.Errorf("%q: %v", counties, got)
		}
	}
	if !(alert{Areas: []string{"040000"}}).concerns("40001") || (alert{Areas: []string{"040000"}}).concerns("12001") {
		t.Error("state")
	}
	if !(alert{Areas: []string{"000000"}}).concerns("40001") {
		t.Error("country")
	}
}

func TestWatchText(t *testing.T) {
	for want, got := range map[string]string{
		"The weather alerts are off":                               watchText("", alertReply{}, "162.4"),
		"The weather alerts wait, because the adapter plays 96.9":  watchText("on", alertReply{Tuned: "96.9"}, "162.4"),
		"The weather alerts are on. The adapter listens to 162.55": watchText("notify", alertReply{Watching: true, Tuned: "162.55"}, "162.55"),
	} {
		if got != want {
			t.Error(got)
		}
	}
}
