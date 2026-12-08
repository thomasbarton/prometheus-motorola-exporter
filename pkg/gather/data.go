package gather

import (
	"time"

	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/hnap"
)

type Collection struct {
	Upstream   []hnap.UpstreamInfo
	Downstream []hnap.DownstreamInfo

	Online bool

	SerialNumber    string
	SoftwareVersion string
	HardwareVersion string
	SpecVersion     string

	BootFile        string
	CustomerVersion string

	// Uptime is the modem's own uptime; zero when it could not be parsed.
	Uptime time.Duration
}
