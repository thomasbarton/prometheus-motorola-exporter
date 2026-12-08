package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/gather"
	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/hnap"
)

// testServer is a Server registered with its own registry, with no gatherer.
func testServer(t *testing.T) (*Server, *prometheus.Registry) {
	t.Helper()
	s := newServer(nil)
	reg := prometheus.NewPedanticRegistry()
	if err := s.RegisterMetrics(reg); err != nil {
		t.Fatal(err)
	}
	return s, reg
}

func TestRecordReplacesSeries(t *testing.T) {
	s, reg := testServer(t)

	// Channel 8's modulation changes between two collections, as it does
	// when the modem goes from Unknown to QAM256.
	s.record(&gather.Collection{Downstream: []hnap.DownstreamInfo{
		{ID: 8, ChannelID: 11, Modulation: "Unknown", LockStatus: "Locked"},
	}})
	s.record(&gather.Collection{Downstream: []hnap.DownstreamInfo{
		{ID: 8, ChannelID: 11, Modulation: "QAM256", LockStatus: "Locked", Signal: 38.8},
	}})

	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "moto_downstream_channel_signal_noise_ratio" {
			continue
		}
		if n := len(mf.GetMetric()); n != 1 {
			t.Fatalf("%d series after the modulation changed, want 1", n)
		}
		for _, l := range mf.GetMetric()[0].GetLabel() {
			if l.GetName() == labelModulation && l.GetValue() != "QAM256" {
				t.Fatalf("modulation %q, want QAM256", l.GetValue())
			}
		}
		return
	}
	t.Fatal("no moto_downstream_channel_signal_noise_ratio")
}

func TestFailedCollectionClearsSeries(t *testing.T) {
	modem := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>busy</html>", http.StatusServiceUnavailable)
	}))
	defer modem.Close()
	endpoint, _ := url.Parse(modem.URL + "/HNAP1/")
	g, err := gather.New(endpoint, "admin", "password")
	if err != nil {
		t.Fatal(err)
	}

	s, _ := testServer(t)
	s.gatherer = g
	s.record(&gather.Collection{Downstream: []hnap.DownstreamInfo{
		{ID: 8, ChannelID: 11, Modulation: "QAM256", LockStatus: "Locked", Signal: 38.8},
	}})
	if n := testutil.CollectAndCount(s.downstream.Signal); n != 1 {
		t.Fatalf("%d downstream series before the failure, want 1", n)
	}

	if err := s.Collect(); err == nil {
		t.Fatal("collected from a modem answering 503")
	}
	for _, v := range s.seriesVecs() {
		if n := testutil.CollectAndCount(v); n != 0 {
			t.Fatalf("%d series left after a failed collection, want 0", n)
		}
	}
	if n := testutil.ToFloat64(s.meta.Attempts.WithLabelValues(resultLoginFailed)); n != 1 {
		t.Fatalf("%v failed logins counted, want 1", n)
	}
}

func TestScrapeNeverSeesHalfRecorded(t *testing.T) {
	s, reg := testServer(t)

	c := &gather.Collection{}
	for i := 1; i <= 4; i++ {
		c.Downstream = append(c.Downstream, hnap.DownstreamInfo{ID: int64(i), ChannelID: int64(i), Modulation: "QAM256"})
	}
	s.record(c)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			s.record(c)
		}
	}()
	for {
		n, err := testutil.GatherAndCount(reg, "moto_downstream_channel_locked")
		if err != nil {
			t.Fatal(err)
		}
		if n != 4 {
			t.Fatalf("a scrape saw %d downstream channels, want 4", n)
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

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

func TestSetSchedule(t *testing.T) {
	const s = time.Second
	for _, c := range []struct {
		interval, maxBackoff         time.Duration
		wantInterval, wantMaxBackoff float64
	}{
		{30 * s, 30 * 60 * s, 30, 1800},
		{30 * s, 0, 30, 0},
		{30 * s, 10 * s, 30, 0}, // at or below interval, nextDelay ignores it
		{15 * 60 * s, 2 * 60 * 60 * s, 900, 7200},
	} {
		m := NewMetaMetrics()
		m.setSchedule(c.interval, c.maxBackoff)
		got := []float64{testutil.ToFloat64(m.Interval), testutil.ToFloat64(m.MaxBackoff)}
		if got[0] != c.wantInterval || got[1] != c.wantMaxBackoff {
			t.Errorf("setSchedule(%v, %v) exported %v, want [%v %v]", c.interval, c.maxBackoff, got, c.wantInterval, c.wantMaxBackoff)
		}
	}
}

func TestRunExportsTheNextCollection(t *testing.T) {
	modem := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>busy</html>", http.StatusServiceUnavailable)
	}))
	defer modem.Close()
	endpoint, _ := url.Parse(modem.URL + "/HNAP1/")
	g, err := gather.New(endpoint, "admin", "password")
	if err != nil {
		t.Fatal(err)
	}

	s, _ := testServer(t)
	s.gatherer = g
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- s.Run(ctx, "127.0.0.1:0", time.Hour, 0) }()
	defer func() {
		cancel()
		if err := <-ran; err != nil {
			t.Error(err)
		}
	}()

	// The first collection starts at once and fails; the next is an
	// interval after it started.
	deadline := time.Now().Add(5 * time.Second)
	for {
		next := time.Unix(0, int64(testutil.ToFloat64(s.meta.NextCollection)*1e9))
		if until := time.Until(next); until > 30*time.Minute {
			if until > time.Hour {
				t.Fatalf("next collection in %v, want at most an hour", until)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("next collection still at %v after the first one failed", next)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunReportsAPortInUse(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	s, _ := testServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// No gatherer: Run must return before it starts collecting.
	err = s.Run(ctx, taken.Addr().String(), time.Hour, 0)
	if err == nil || !strings.Contains(err.Error(), "unable to listen") {
		t.Fatalf("want an error about listening, got %v", err)
	}
}

func TestBuildInfo(t *testing.T) {
	_, reg := testServer(t)
	n, err := testutil.GatherAndCount(reg, "moto_exporter_build_info")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d moto_exporter_build_info series, want 1", n)
	}
}
