package hnap

import (
	"testing"
	"time"
)

func TestUptimeDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"4 days 08h:57m:40s": 4*24*time.Hour + 8*time.Hour + 57*time.Minute + 40*time.Second,
		"1 day 00h:00m:01s":  24*time.Hour + time.Second,
		"0 days 00h:14m:09s": 14*time.Minute + 9*time.Second,
		"03h:02m:01s":        3*time.Hour + 2*time.Minute + time.Second,
	} {
		r := MotoStatusConnectionInfoResponse{Uptime: in}
		got, err := r.UptimeDuration()
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "unknown", "4 days"} {
		r := MotoStatusConnectionInfoResponse{Uptime: in}
		if _, err := r.UptimeDuration(); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
}
