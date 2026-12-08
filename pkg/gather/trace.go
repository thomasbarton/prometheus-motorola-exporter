package gather

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

const maxResponseBytes = 1 << 20

// do sends req, reads and closes the whole response, and logs each step's
// timing. When the modem stops answering, the step a request stops at says
// which layer is stuck: no TCP connection, no TLS handshake, or no answer to
// a request it received.
func (g *Gatherer) do(name string, req *http.Request) (*http.Response, []byte, error) {
	t := &requestTrace{start: time.Now()}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), t.clientTrace()))

	resp, err := g.client.Do(req)
	var body []byte
	if err == nil {
		body, err = io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		resp.Body.Close()
	}
	t.log(name, resp, len(body), err)
	return resp, body, err
}

// requestTrace is written from net/http's dialing goroutine, which can
// outlive the request when it times out mid-connect.
type requestTrace struct {
	mu sync.Mutex

	start        time.Time
	connectStart time.Time
	connected    time.Time
	tlsStart     time.Time
	tlsDone      time.Time
	wrote        time.Time
	firstByte    time.Time
	local        string
}

func (t *requestTrace) set(field *time.Time) {
	t.mu.Lock()
	*field = time.Now()
	t.mu.Unlock()
}

func (t *requestTrace) clientTrace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		ConnectStart: func(string, string) { t.set(&t.connectStart) },
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				t.set(&t.connected)
			}
		},
		TLSHandshakeStart: func() { t.set(&t.tlsStart) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err == nil {
				t.set(&t.tlsDone)
			}
		},
		GotConn: func(info httptrace.GotConnInfo) {
			t.mu.Lock()
			t.local = info.Conn.LocalAddr().String()
			t.mu.Unlock()
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				t.set(&t.wrote)
			}
		},
		GotFirstResponseByte: func() { t.set(&t.firstByte) },
	}
}

// stuckAt names the first step that didn't finish.
func (t *requestTrace) stuckAt() string {
	switch {
	case t.connected.IsZero():
		return "connect"
	case !t.tlsStart.IsZero() && t.tlsDone.IsZero():
		return "tls"
	case t.wrote.IsZero():
		return "send"
	case t.firstByte.IsZero():
		return "wait"
	default:
		return "read"
	}
}

func (t *requestTrace) log(name string, resp *http.Response, n int, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	ms := func(from, to time.Time) int64 { return to.Sub(from).Milliseconds() }
	fields := logrus.Fields{
		"request": name,
		"took_ms": ms(t.start, time.Now()),
	}
	if !t.connected.IsZero() {
		fields["connect_ms"] = ms(t.connectStart, t.connected)
	}
	if t.local != "" {
		fields["local"] = t.local
	}
	if !t.tlsDone.IsZero() {
		fields["tls_ms"] = ms(t.tlsStart, t.tlsDone)
	}
	if !t.firstByte.IsZero() && !t.wrote.IsZero() {
		fields["wait_ms"] = ms(t.wrote, t.firstByte)
	}
	if resp != nil {
		fields["status"] = resp.StatusCode
		fields["bytes"] = n
	}
	entry := logrus.WithFields(fields)
	if err != nil {
		entry.WithError(err).WithField("stuck_at", t.stuckAt()).Warn("modem request failed")
		return
	}
	entry.Info("modem request")
}
