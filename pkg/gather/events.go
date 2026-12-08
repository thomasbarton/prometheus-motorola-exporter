package gather

import (
	"encoding/json"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/thomasbarton/prometheus-motorola-exporter/pkg/hnap"
)

// logNewEvents logs the modem's event log entries that weren't in it at the
// last collection, so all of them at the first. If the modem keeps logging
// while its web server is hung, the first collection afterwards shows what
// it logged meanwhile.
func (g *Gatherer) logNewEvents(response *hnap.GetMultipleHNAPsResponse) {
	raw, err := response.GetJSON(hnap.GetMotoStatusLog)
	var entries []string
	if err == nil {
		entries, err = eventLogEntries(raw)
	}
	if err != nil {
		if g.events == nil {
			logrus.WithError(err).Warn("no readable event log in the modem's response")
			g.events = map[string]bool{}
		}
		return
	}
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !g.events[e] && !seen[e] {
			logrus.WithField("event", e).Info("modem event")
		}
		seen[e] = true
	}
	g.events = seen
}

// eventLogEntries splits the event log, the longest string in the response
// other than its *Result. Its entry separator isn't documented: "}-{" and
// then "|+|" are tried, and a log with neither is one entry.
func eventLogEntries(raw json.RawMessage) ([]string, error) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	var list string
	for k, v := range fields {
		if s, ok := v.(string); ok && !strings.HasSuffix(k, "Result") && len(s) > len(list) {
			list = s
		}
	}
	parts := []string{list}
	for _, sep := range []string{"}-{", "|+|"} {
		if strings.Contains(list, sep) {
			parts = strings.Split(list, sep)
			break
		}
	}
	var entries []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			entries = append(entries, p)
		}
	}
	return entries, nil
}
