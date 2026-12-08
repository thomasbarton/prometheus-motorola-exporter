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

// scriptedModem answers the challenge request with challengeBody and the
// login (the request carrying HNAP_AUTH) with loginBody, both HTTP 200.
func scriptedModem(t *testing.T, challengeBody, loginBody string) *Gatherer {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("HNAP_AUTH") == "" {
			_, _ = w.Write([]byte(challengeBody))
			return
		}
		_, _ = w.Write([]byte(loginBody))
	}))
	t.Cleanup(srv.Close)

	endpoint, err := url.Parse(srv.URL + "/HNAP1/")
	if err != nil {
		t.Fatal(err)
	}
	g, err := New(endpoint, "admin", "password")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

const okChallenge = `{"LoginResponse":{"Challenge":"c","PublicKey":"k","Cookie":"u","LoginResult":"OK"}}`

func TestLoginResult(t *testing.T) {
	for _, c := range []struct {
		name, challenge, login string
		wantErr                string // "" for success
	}{
		{"ok", okChallenge, `{"LoginResponse":{"LoginResult":"OK"}}`, ""},
		{"no result is let through", okChallenge, ``, ""},
		{"failed", okChallenge, `{"LoginResponse":{"LoginResult":"FAILED"}}`, `LoginResult "FAILED"`},
		{"no challenge", `{"LoginResponse":{"LoginResult":"FAILED"}}`, ``, "no login challenge"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := scriptedModem(t, c.challenge, c.login).Login()
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("want success, got %v", err)
			case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
				t.Fatalf("want an error containing %q, got %v", c.wantErr, err)
			}
		})
	}
}
