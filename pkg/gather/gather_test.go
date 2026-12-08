package gather

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// countingConn counts itself out of open when net/http closes it.
type countingConn struct {
	net.Conn
	open   *int64
	closed int32
}

func (c *countingConn) Close() error {
	if atomic.CompareAndSwapInt32(&c.closed, 0, 1) {
		atomic.AddInt64(c.open, -1)
	}
	return c.Conn.Close()
}

// fakeModem answers the two Login steps. It sends the challenge in two
// chunks, the JSON and then a trailing newline, so a reader that stops at
// the end of the JSON value never sees EOF: net/http then keeps the
// connection until the body is closed.
func fakeModem(t *testing.T) *httptest.Server {
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("HNAP_AUTH") == "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"LoginResponse":{"Challenge":"c","PublicKey":"k","Cookie":"u","LoginResult":"OK"}}`))
			w.(http.Flusher).Flush()
			time.Sleep(10 * time.Millisecond)
			_, _ = w.Write([]byte("\n"))
			return
		}
		_, _ = w.Write([]byte(`{"LoginResponse":{"LoginResult":"OK"}}`))
	}))
}

func TestLoginClosesEveryConnection(t *testing.T) {
	srv := fakeModem(t)
	defer srv.Close()

	endpoint, err := url.Parse(srv.URL + "/HNAP1/")
	if err != nil {
		t.Fatal(err)
	}
	g, err := New(endpoint, "admin", "password")
	if err != nil {
		t.Fatal(err)
	}

	var open int64
	tr := g.client.Transport.(*http.Transport)
	dialer := &net.Dialer{}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		atomic.AddInt64(&open, 1)
		return &countingConn{Conn: c, open: &open}, nil
	}

	const logins = 5
	for i := 0; i < logins; i++ {
		if err := g.Login(); err != nil {
			t.Fatalf("login %d: %v", i+1, err)
		}
	}

	// net/http closes a finished connection from its own goroutine.
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt64(&open) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := atomic.LoadInt64(&open); n != 0 {
		t.Fatalf("%d of the connections opened by %d logins are still open", n, logins)
	}
}

func TestLoginReportsChallengeHTTPStatus(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>busy</html>", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	endpoint, _ := url.Parse(srv.URL + "/HNAP1/")
	g, _ := New(endpoint, "admin", "password")
	err := g.Login()
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("want an error naming HTTP 503, got %v", err)
	}
}
