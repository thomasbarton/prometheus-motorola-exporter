package main

import (
	"testing"
	"time"
)

func TestNextDelay(t *testing.T) {
	const s = time.Second
	for _, c := range []struct {
		interval, maxBackoff time.Duration
		failures             int
		want                 time.Duration
	}{
		{30 * s, 0, 0, 30 * s},
		{30 * s, 0, 5, 30 * s},           // backoff off: retry every interval
		{30 * s, 30 * s, 5, 30 * s},      // max at interval is off too
		{30 * s, 30 * 60 * s, 0, 30 * s}, // healthy: interval
		{30 * s, 30 * 60 * s, 1, 60 * s},
		{30 * s, 30 * 60 * s, 3, 240 * s},
		{30 * s, 30 * 60 * s, 6, 30 * 60 * s}, // 1920s capped
		{30 * s, 30 * 60 * s, 1000, 30 * 60 * s},
	} {
		if got := nextDelay(c.interval, c.maxBackoff, c.failures); got != c.want {
			t.Errorf("nextDelay(%v, %v, %d) = %v, want %v", c.interval, c.maxBackoff, c.failures, got, c.want)
		}
	}
}
