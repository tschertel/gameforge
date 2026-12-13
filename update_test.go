package main

import (
	"testing"
	"time"

	"gameforge/internal/config"
)

// TestUpdateChoice reads the settings of the update check as the About
// window's list shows them, and how often the check runs.
func TestUpdateChoice(t *testing.T) {
	on, off := true, false
	cases := []struct {
		check *bool
		every string
		want  int
		dur   int
	}{
		{nil, "", 0, 1},
		{&off, "weekly", 0, 1},
		{&on, "", 1, 1},
		{&on, "daily", 1, 1},
		{&on, "weekly", 2, 7},
		{&on, "monthly", 3, 30},
		{&on, "hourly", 1, 1},
	}
	for _, c := range cases {
		u := &ui{cfg: &config.Config{UpdateCheck: c.check, UpdateEvery: c.every}}
		if got := u.updateChoice(); got != c.want {
			t.Errorf("%v %q: choice %d, want %d", c.check, c.every, got, c.want)
		}
		if got := u.updateEvery(); got != c.dur {
			t.Errorf("%v %q: every %v, want %v", c.check, c.every, got, c.dur)
		}
	}
}

// TestUpdateQuestion: asked the first time; asked again only by who said
// yes before the check was counted, once.
func TestUpdateQuestion(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		cfg  config.Config
		want string
	}{
		{config.Config{}, "upd.ask"},
		{config.Config{UpdateCheck: &yes}, "upd.ask_again"},
		{config.Config{UpdateCheck: &no}, ""},
		{config.Config{UpdateCheck: &yes, UpdateConsent: updateConsent}, ""},
		{config.Config{UpdateCheck: &no, UpdateConsent: updateConsent}, ""},
	} {
		if got := updateQuestion(&c.cfg); got != c.want {
			t.Errorf("%+v: %q, want %q", c.cfg, got, c.want)
		}
	}
}

// TestDueAfter counts calendar days, not 24-hour spans: a check made
// yesterday at 15:00 is due today at 09:00.
func TestDueAfter(t *testing.T) {
	loc := time.FixedZone("BRT", -3*3600)
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, loc) }
	cases := []struct {
		last, now time.Time
		days      int
		want      bool
	}{
		{at(12, 15), at(13, 9), 1, true},
		{at(13, 0), at(13, 23), 1, false},
		{at(12, 23), at(13, 0), 1, true},
		{at(6, 15), at(13, 9), 7, true},
		{at(7, 9), at(13, 23), 7, false},
		{time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC), at(13, 9), 1, true}, // 22:00 on the 12th here
		{time.Time{}, at(13, 9), 30, true},
	}
	for _, c := range cases {
		if got := dueAfter(c.last, c.now, c.days); got != c.want {
			t.Errorf("last %v, now %v, %d days: %v, want %v", c.last, c.now, c.days, got, c.want)
		}
	}
}
