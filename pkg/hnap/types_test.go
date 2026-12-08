package hnap

import (
	"encoding/json"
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

func TestStartupSequenceFields(t *testing.T) {
	// From an MB8600's GetMotoStatusStartupSequenceResponse (see actions.go).
	const data = `{"MotoConnDSFreq": "663000000 Hz", "MotoConnDSComment": "Locked",
		"MotoConnConnectivityStatus": "OK", "MotoConnConnectivityComment": "Operational",
		"MotoConnBootStatus": "OK", "MotoConnBootComment": "Operational",
		"MotoConnConfigurationFileStatus": "OK", "MotoConnConfigurationFileComment": "d11_m_mb8600_gigabit_c01.cm",
		"MotoConnSecurityStatus": "Enabled", "MotoConnSecurityComment": "BPI+",
		"GetMotoStatusStartupSequenceResult": "OK"}`

	var r MotoStatusStartupSequenceResponse
	if err := json.Unmarshal([]byte(data), &r); err != nil {
		t.Fatal(err)
	}
	if r.BootStatus != "OK" || r.BootComment != "Operational" {
		t.Errorf("boot status %q, comment %q; want OK, Operational", r.BootStatus, r.BootComment)
	}
	if r.ConfigurationFileName != "d11_m_mb8600_gigabit_c01.cm" {
		t.Errorf("configuration file %q", r.ConfigurationFileName)
	}
	if got := r.DownstreamFrequencyHZ(); got != 663000000 {
		t.Errorf("downstream frequency %v, want 663000000", got)
	}
}
