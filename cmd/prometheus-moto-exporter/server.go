package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	versioncollector "github.com/prometheus/client_golang/prometheus/collectors/version"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"

	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/gather"
	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/hnap"
)

const (
	labelChannel         = "channel"
	labelChannelID       = "channel_id"
	labelModulation      = "modulation"
	labelSerial          = "serial"
	labelSoftwareVersion = "software_version"
	labelHardwareVersion = "hardware_version"
	labelCustomerVersion = "customer_version"
	labelSpecVersion     = "spec_version"
	labelBootFile        = "boot_file"

	namespace = "moto"
)

type serverRegistry interface {
	prometheus.Gatherer
	prometheus.Registerer
}

type Server struct {
	gatherer *gather.Gatherer

	upstream   *upstreamMetrics
	downstream *downstreamMetrics
	device     *deviceMetrics

	meta *metaMetrics

	// mu guards the channel and device gauges while record replaces them or
	// clear removes them.
	mu sync.RWMutex

	registry serverRegistry
}

func newServer(gatherer *gather.Gatherer) *Server {
	return &Server{
		gatherer: gatherer,

		upstream:   NewUpstreamMetrics(),
		downstream: NewDownstreamMetrics(),
		device:     NewDeviceMetrics(),
		meta:       NewMetaMetrics(),
	}
}

func NewServer(gatherer *gather.Gatherer) (*Server, error) {
	s := newServer(gatherer)

	// Add the metrics to the default registerer, user can change this later if
	// they're using another.

	// NOTE: this will cause the default registry to contain the metric even if
	// the user does change it. The usage here doesn't bump into any issue with
	// this.
	reg, ok := prometheus.DefaultRegisterer.(serverRegistry)
	if !ok {
		return nil, errors.New("unable to use default registry")
	}
	err := s.RegisterMetrics(reg)
	if err != nil {
		return nil, err
	}

	return s, nil
}

// RegisterMetrics adds the Servers managed metrics to the provided registry and
// updates itself to track this registry.
func (s *Server) RegisterMetrics(reg serverRegistry) error {
	s.registry = reg

	err := s.meta.RegisterMetrics(reg)
	if err != nil {
		return err
	}
	// moto_exporter_build_info{version,revision,...} 1: which build is running.
	err = reg.Register(versioncollector.NewCollector("moto_exporter"))
	if err != nil {
		return err
	}
	return reg.Register(&guardedCollector{mu: &s.mu, vecs: s.seriesVecs()})
}

// seriesVecs are the channel and device gauges, which record replaces on
// every successful collection and clear removes after a failed one.
func (s *Server) seriesVecs() []*prometheus.GaugeVec {
	var vecs []*prometheus.GaugeVec
	vecs = append(vecs, s.downstream.vecs()...)
	vecs = append(vecs, s.upstream.vecs()...)
	return append(vecs, s.device.vecs()...)
}

// guardedCollector reports gauges under a read lock, so a scrape waits while
// record clears and refills them instead of seeing them half done.
type guardedCollector struct {
	mu   *sync.RWMutex
	vecs []*prometheus.GaugeVec
}

func (g *guardedCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, v := range g.vecs {
		v.Describe(ch)
	}
}

func (g *guardedCollector) Collect(ch chan<- prometheus.Metric) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, v := range g.vecs {
		v.Collect(ch)
	}
}

func (s *Server) Collect() error {
	// TODO: track requests separately
	spanTimer := prometheus.NewTimer(s.meta.CollectionTime)
	defer func() {
		spanTimer.ObserveDuration()
		logrus.WithFields(logrus.Fields{
			"context": "collect",
		}).Info("finished collecting")
	}()

	err := s.gatherer.Login()
	if err != nil {
		s.clear()
		s.meta.Attempts.WithLabelValues(resultLoginFailed).Inc()
		return err
	}
	collect, err := s.gatherer.Gather()
	if err != nil {
		s.clear()
		s.meta.Attempts.WithLabelValues(resultGatherFailed).Inc()
		return err
	}

	s.record(collect)

	s.meta.Attempts.WithLabelValues(resultSuccess).Inc()
	s.meta.LastSuccess.SetToCurrentTime()

	return nil
}

// record replaces the channel and device series with one collection's. A
// series the modem no longer reports, such as a channel whose modulation
// changed, would otherwise keep its last value until the exporter restarts.
func (s *Server) record(c *gather.Collection) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.resetSeries()
	for i := range c.Downstream {
		s.downstream.RecordOne(&c.Downstream[i])
	}
	for i := range c.Upstream {
		s.upstream.RecordOne(&c.Upstream[i])
	}
	s.device.RecordOne(c)
}

// clear removes the channel and device series after a failed collection, so
// /metrics doesn't serve old values as current ones. Prometheus marks them
// stale on its next scrape, and graphs show a gap until a collection works.
func (s *Server) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.resetSeries()
}

// resetSeries removes every channel and device series. Hold mu to call it.
func (s *Server) resetSeries() {
	for _, v := range s.seriesVecs() {
		v.Reset()
	}
}

// setSchedule exports the collection settings. A maxBackoff at or below
// interval is exported as 0, since nextDelay ignores it.
func (m *metaMetrics) setSchedule(interval, maxBackoff time.Duration) {
	m.Interval.Set(interval.Seconds())
	if maxBackoff <= interval {
		maxBackoff = 0
	}
	m.MaxBackoff.Set(maxBackoff.Seconds())
}

// nextDelay is how long after the start of one collection the next starts.
// Each failure in a row doubles it, up to maxBackoff. A maxBackoff at or
// below interval turns this off.
func nextDelay(interval, maxBackoff time.Duration, failures int) time.Duration {
	if failures == 0 || maxBackoff <= interval {
		return interval
	}
	d := interval
	for i := 0; i < failures && d < maxBackoff; i++ {
		d *= 2
	}
	if d > maxBackoff {
		d = maxBackoff
	}
	return d
}

func (s *Server) Run(ctx context.Context, addr string, interval, maxBackoff time.Duration) error {
	log := logrus.WithField("context", "server")

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(s.registry, promhttp.HandlerOpts{
		ErrorLog:      log.WithField("handler", "prometheus"),
		ErrorHandling: promhttp.ContinueOnError,
	}))

	srv := &http.Server{
		Addr:    addr,
		Handler: mux,
	}

	// Listen before collecting, so a port that's taken stops the exporter
	// instead of leaving it collecting with nothing serving /metrics.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("unable to listen on %s: %w", addr, err)
	}

	log.Infof("starting server on %s", addr)
	s.meta.setSchedule(interval, maxBackoff)

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	collectCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	group, groupCtx := errgroup.WithContext(collectCtx)
	group.Go(func() error {
		log := log.WithField("context", "collect")
		collect := func() bool {
			log.Info("collecting")
			err := s.Collect()
			if err != nil {
				log.WithError(err).Error("collection error")
				return false
			}
			log.Info("completed successfully")
			return true
		}

		// Collections start interval apart, or straight after one another
		// when one takes longer than that, as the ticker this replaces did.
		failures := 0
		timer := time.NewTimer(0)
		defer timer.Stop()
		s.meta.NextCollection.SetToCurrentTime()
		for {
			select {
			case <-timer.C:
				start := time.Now()
				if collect() {
					failures = 0
				} else {
					failures++
				}
				delay := nextDelay(interval, maxBackoff, failures)
				wait := delay - time.Since(start)
				if wait < 0 {
					wait = 0
				}
				if delay > interval {
					// delay counts from the failed collection's start, which
					// can be 45s ago: log the wait that's actually left.
					log.Infof("%d failed in a row, next collection in %s (%s after this one started)",
						failures, wait.Round(time.Second), delay)
				}
				timer.Reset(wait)
				s.meta.NextCollection.Set(float64(time.Now().Add(wait).UnixNano()) / 1e9)
			case <-collectCtx.Done():
				return nil
			}
		}
	})

	// Serve returns before Shutdown only on an error; stop collecting then.
	var runErr error
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		log.WithError(err).Error("server returned an error")
		runErr = fmt.Errorf("serving /metrics: %w", err)
	}
	cancel()
	<-groupCtx.Done()

	const shutdownTimeout = time.Second * 5
	log.Info("shutting down server")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.WithError(err).Error("unable to shutdown server")
		return err
	}

	log.Info("server shutdown")

	return runErr
}

// metaMetrics are internal metrics having to do with the server and collection
// process, ie: not the collected data.
type metaMetrics struct {
	CollectionTime prometheus.Histogram
	// Attempts counts collections by result. Unlike the device and channel
	// gauges, which a failure clears, these and LastSuccess stay, so they say
	// how collections are going while the modem doesn't answer.
	Attempts    *prometheus.CounterVec
	LastSuccess prometheus.Gauge
	// Interval and MaxBackoff are the --interval and --max-backoff settings,
	// so a dashboard can say how often the exporter contacts the modem.
	Interval   prometheus.Gauge
	MaxBackoff prometheus.Gauge
	// NextCollection is when the next collection starts: interval after the
	// last one started, or later during backoff.
	NextCollection prometheus.Gauge
}

const (
	resultSuccess      = "success"
	resultLoginFailed  = "login_failed"
	resultGatherFailed = "gather_failed"
)

// NewMetaMetrics prepares a set of metrics for tracking internal server and
// collection process metrics.
func NewMetaMetrics() *metaMetrics {
	m := &metaMetrics{
		CollectionTime: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: namespace,
			Subsystem: "collection",
			Name:      "seconds",
			Buckets:   []float64{1, 5, 10, 15, 30, 45, 60},
			Help:      "time taken to perform collection from device in seconds",
		}),
		Attempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: "collection",
			Name:      "attempts_total",
			Help:      "collections from the device by result: success, login_failed or gather_failed",
		}, []string{"result"}),
		LastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: "collection",
			Name:      "last_success_timestamp_seconds",
			Help:      "unix time of the last successful collection; 0 if none since the exporter started",
		}),
		Interval: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: "collection",
			Name:      "interval_seconds",
			Help:      "time between the starts of collections while they succeed (--interval)",
		}),
		MaxBackoff: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: "collection",
			Name:      "max_backoff_seconds",
			Help:      "longest time between collections after failures in a row (--max-backoff); 0 when backoff is off",
		}),
		NextCollection: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: "collection",
			Name:      "next_timestamp_seconds",
			Help:      "unix time the next collection starts; in the past while one is running",
		}),
	}
	// Start every result at 0 so increase() sees the first one.
	for _, result := range []string{resultSuccess, resultLoginFailed, resultGatherFailed} {
		m.Attempts.WithLabelValues(result)
	}
	return m
}

// RegisterMetrics adds metrics to the provided registry.
func (m *metaMetrics) RegisterMetrics(reg prometheus.Registerer) error {
	cs := []prometheus.Collector{
		m.CollectionTime,
		m.Attempts,
		m.LastSuccess,
		m.Interval,
		m.MaxBackoff,
		m.NextCollection,
	}

	for _, c := range cs {
		err := reg.Register(c)
		if err != nil {
			return err
		}
	}

	return nil
}

// downstreamMetrics are the metrics maintained for Downstream Channels.
type downstreamMetrics struct {
	// 0 or 1
	Locked    *prometheus.GaugeVec
	Frequency *prometheus.GaugeVec
	// TODO: make these counters with Set(), the standard Counter does not allow
	// this.
	Uncorrected *prometheus.GaugeVec
	Corrected   *prometheus.GaugeVec
	Signal      *prometheus.GaugeVec
	Power       *prometheus.GaugeVec
}

func NewDownstreamMetrics() *downstreamMetrics {
	const subsystem = "downstream_channel"

	var labels = []string{
		labelChannel,
		labelChannelID,
		labelModulation,
	}

	return &downstreamMetrics{
		Locked: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "locked",
			Help:      "channel locked status",
		}, labels),
		Frequency: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "frequency",
			Help:      "channel frequency in Hz",
		}, labels),
		Corrected: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "corrected_total",
			Help:      "corrected symbols",
		}, labels),
		Uncorrected: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "uncorrected_total",
			Help:      "uncorrected symbols",
		}, labels),
		Signal: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "signal_noise_ratio",
			Help:      "signal to noise ratio measured in dB",
		}, labels),
		Power: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "power_dbmv",
			Help:      "channel power level in dBmV",
		}, labels),
	}
}

// vecs lists the downstream channel gauges.
func (m *downstreamMetrics) vecs() []*prometheus.GaugeVec {
	return []*prometheus.GaugeVec{
		m.Locked,
		m.Frequency,
		m.Uncorrected,
		m.Corrected,
		m.Signal,
		m.Power,
	}
}

func (m *downstreamMetrics) RecordOne(info *hnap.DownstreamInfo) {
	labels := prometheus.Labels{
		labelChannel:    fmt.Sprintf("%d", info.ID),
		labelChannelID:  fmt.Sprintf("%d", info.ChannelID),
		labelModulation: info.Modulation,
	}

	var locked float64
	if info.LockStatus == "Locked" {
		locked = 1
	}

	m.Locked.With(labels).Set(locked)
	m.Frequency.With(labels).Set(info.Frequency)
	m.Power.With(labels).Set(info.DecibelMillivolts)
	m.Corrected.With(labels).Set(float64(info.Corrected))
	m.Uncorrected.With(labels).Set(float64(info.Uncorrected))
	m.Signal.With(labels).Set(info.Signal)
}

type upstreamMetrics struct {
	// 0 or 1
	Locked     *prometheus.GaugeVec
	Frequency  *prometheus.GaugeVec
	SymbolRate *prometheus.GaugeVec
	Power      *prometheus.GaugeVec
}

// NewUpstreamMetrics prepares the metrics for upstream channels.
func NewUpstreamMetrics() *upstreamMetrics {
	const subsystem = "upstream_channel"

	labels := []string{
		labelChannel,
		labelChannelID,
		labelModulation,
	}

	return &upstreamMetrics{
		Locked: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "locked",
			Help:      "channel locked status",
		}, labels),
		Frequency: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "frequency",
			Help:      "channel frequency in Hz",
		}, labels),
		SymbolRate: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "symbol_rate",
			Help:      "instantaneous symbols per second rate",
		}, labels),
		Power: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "power_dbmv",
			Help:      "channel power level in dBmV",
		}, labels),
	}
}

// vecs lists the upstream channel gauges.
func (m *upstreamMetrics) vecs() []*prometheus.GaugeVec {
	return []*prometheus.GaugeVec{
		m.Locked,
		m.Frequency,
		m.SymbolRate,
		m.Power,
	}
}

func (m *upstreamMetrics) RecordOne(info *hnap.UpstreamInfo) {
	labels := prometheus.Labels{
		labelChannel:    fmt.Sprintf("%d", info.ID),
		labelChannelID:  fmt.Sprintf("%d", info.Channel),
		labelModulation: info.Modulation,
	}

	var locked float64
	if info.LockStatus == "Locked" {
		locked = 1
	}

	m.Locked.With(labels).Set(locked)
	m.Frequency.With(labels).Set(info.Frequency)
	m.SymbolRate.With(labels).Set(float64(info.SymbolRate))
	m.Power.With(labels).Set(info.DecibelMillivolts)
}

type deviceMetrics struct {
	Device    *prometheus.GaugeVec
	Connected *prometheus.GaugeVec
	Uptime    *prometheus.GaugeVec
}

// NewDeviceMetrics prepares the metrics for the modem itself.
func NewDeviceMetrics() *deviceMetrics {
	const subsystem = "device"

	return &deviceMetrics{
		Device: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "hardware_info",
			Help:      "the modem's serial number and versions, as labels; always 1",
		}, []string{
			labelSerial,
			labelSoftwareVersion,
			labelHardwareVersion,
			labelCustomerVersion,
			labelSpecVersion,
			labelBootFile,
		}),
		Connected: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "connected_status",
			Help:      "1 if the modem reports itself online, else 0",
		}, []string{
			labelSerial,
		}),
		Uptime: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystem,
			Name:      "uptime_seconds",
			Help:      "the modem's uptime as it reports it; a drop is a modem reboot",
		}, []string{
			labelSerial,
		}),
	}
}

// vecs lists the device gauges.
func (m *deviceMetrics) vecs() []*prometheus.GaugeVec {
	return []*prometheus.GaugeVec{
		m.Device,
		m.Connected,
		m.Uptime,
	}
}

func (m *deviceMetrics) RecordOne(info *gather.Collection) {
	m.Device.With(prometheus.Labels{
		labelSerial:          info.SerialNumber,
		labelSoftwareVersion: info.SoftwareVersion,
		labelHardwareVersion: info.HardwareVersion,
		labelCustomerVersion: info.CustomerVersion,
		labelSpecVersion:     info.SpecVersion,
		labelBootFile:        info.BootFile,
	}).Set(1)

	var connected float64
	if info.Online {
		connected = 1
	}
	m.Connected.With(prometheus.Labels{
		labelSerial: info.SerialNumber,
	}).Set(connected)

	if info.Uptime > 0 {
		m.Uptime.With(prometheus.Labels{
			labelSerial: info.SerialNumber,
		}).Set(info.Uptime.Seconds())
	}
}
