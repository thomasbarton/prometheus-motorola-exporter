package gather

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func requestEntries(hook *logtest.Hook) []*logrus.Entry {
	var out []*logrus.Entry
	for _, e := range hook.AllEntries() {
		if _, ok := e.Data["request"]; ok {
			out = append(out, e)
		}
	}
	return out
}

func TestDoLogsEachRequest(t *testing.T) {
	hook := logtest.NewGlobal()
	srv := fakeModem(t)
	defer srv.Close()
	endpoint, _ := url.Parse(srv.URL + "/HNAP1/")
	g, _ := New(endpoint, "admin", "password")

	if err := g.Login(); err != nil {
		t.Fatal(err)
	}
	entries := requestEntries(hook)
	if len(entries) != 2 {
		t.Fatalf("%d request lines, want 2", len(entries))
	}
	for i, want := range []string{"challenge", "login"} {
		e := entries[i]
		if e.Data["request"] != want || e.Level != logrus.InfoLevel || e.Data["status"] != 200 {
			t.Errorf("line %d: %s %v, want %s at info with status 200", i, e.Level, e.Data, want)
		}
		for _, f := range []string{"connect_ms", "tls_ms", "wait_ms", "bytes", "local"} {
			if _, ok := e.Data[f]; !ok {
				t.Errorf("line %d has no %s: %v", i, f, e.Data)
			}
		}
	}
}

func TestDoNamesTheStepThatHung(t *testing.T) {
	// Accepts TCP connections and never answers, so TLS can't finish.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		var held []net.Conn
		defer func() {
			for _, c := range held {
				c.Close()
			}
		}()
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()

	// Completes TLS, then never answers the request.
	done := make(chan struct{})
	mute := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer mute.Close()
	defer close(done)

	for _, c := range []struct {
		url  string
		want string
	}{
		{"https://" + silent.Addr().String() + "/HNAP1/", "tls"},
		{mute.URL + "/HNAP1/", "wait"},
	} {
		hook := logtest.NewGlobal()
		endpoint, _ := url.Parse(c.url)
		g, _ := New(endpoint, "admin", "password")
		g.client.Timeout = 300 * time.Millisecond

		if err := g.Login(); err == nil {
			t.Fatalf("%s: login worked", c.url)
		}
		entries := requestEntries(hook)
		if len(entries) != 1 {
			t.Fatalf("%s: %d request lines, want 1", c.url, len(entries))
		}
		e := entries[0]
		if e.Level != logrus.WarnLevel || e.Data["stuck_at"] != c.want {
			t.Errorf("%s: %s stuck_at=%v, want warning stuck_at=%s", c.url, e.Level, e.Data["stuck_at"], c.want)
		}
	}
}
