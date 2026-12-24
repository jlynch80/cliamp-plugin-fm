package main

import (
	"slices"
	"time"
)

const (
	watchLease = 20 * time.Second // the plugin asks again before this time
	watchRetry = 30 * time.Second // after an adapter error
	alertsKept = 20
)

// alerts has the messages of the weather stations and the state of the watch:
// the adapter then stays on the weather channel while it has no other work.
type alerts struct {
	list  []alert
	last  int // number of the last alert
	freq  int // channel of the watch
	until time.Time
	retry time.Time
	err   string
}

// addAlert saves a message. A station can send the same message again.
func (r *radio) addAlert(header string) {
	now := time.Now()
	a, ok := parseAlert(header, now)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	w := &r.alerts
	for i := range w.list {
		if w.list[i].header == a.header && now.Sub(w.list[i].heard) < time.Hour {
			w.list[i].Ended = false
			return
		}
	}
	w.add(a)
}

func (w *alerts) add(a alert) int {
	w.last++
	a.ID = w.last
	w.list = append(w.list, a)
	if len(w.list) > alertsKept {
		w.list = slices.Clone(w.list[1:])
	}
	return a.ID
}

// endAlert marks the end of the voice message.
func (r *radio) endAlert() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.alerts.list {
		r.alerts.list[i].Ended = true
	}
}

func (r *radio) testAlert() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	id := r.alerts.add(alert{Event: "DMO", Name: "Test of the weather alerts", Level: levelWarning,
		Areas: []string{"000000"}, Sent: now, Until: now.Add(time.Minute), Clock: now.Add(time.Minute).Format("3:04 PM"), heard: now})
	time.AfterFunc(15*time.Second, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for i := range r.alerts.list {
			if r.alerts.list[i].ID == id {
				r.alerts.list[i].Ended = true
			}
		}
	})
}

// watchWeather starts or extends the watch.
func (r *radio) watchWeather(freq int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.alerts.freq != freq {
		r.alerts.retry = time.Time{}
	}
	r.alerts.freq, r.alerts.until = freq, time.Now().Add(watchLease)
}

// watched returns the channel of the watch, or 0.
func (r *radio) watched() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Now().After(r.alerts.until) {
		return 0
	}
	return r.alerts.freq
}

// keepWatch puts the adapter on the weather channel when it is free.
func (r *radio) keepWatch() {
	freq := r.watched()
	r.mu.Lock()
	wait := time.Now().Before(r.alerts.retry)
	r.mu.Unlock()
	if freq == 0 || wait || r.scanning() {
		return
	}
	r.tuneMu.Lock()
	defer r.tuneMu.Unlock()
	if r.current() != nil || r.scanning() {
		return
	}
	_, err := r.tuneLocked(freq, true)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.alerts.err = ""
	if err != nil {
		r.alerts.err, r.alerts.retry = err.Error(), time.Now().Add(watchRetry)
	}
}

func (r *radio) alertStatus() map[string]any {
	watch := r.watched()
	playing := ""
	if s := r.current(); s != nil && s.alive() {
		playing = freqName(s.freq)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return map[string]any{"alerts": append([]alert{}, r.alerts.list...), "last": r.alerts.last,
		"watching": watch != 0 && playing == freqName(watch), "tuned": playing, "error": r.alerts.err}
}
