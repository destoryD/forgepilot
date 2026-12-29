// Package testhttp runs the same provider fixtures over private in-memory
// connections and, in a separate CI pass, real loopback TCP. Tests only.
package testhttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

type Server struct {
	URL    string
	Client *http.Client
	Close  func()
}

// New starts a local provider. The test can close it early to simulate dial
// failures. Production clients and external network access are not required.
func New(t testing.TB, h http.HandlerFunc) *Server {
	t.Helper()
	if os.Getenv("FORGEPILOT_TEST_LOOPBACK") == "1" {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		client := s.Client()
		client.Timeout = 5 * time.Second
		return &Server{URL: s.URL, Client: client, Close: s.Close}
	}
	return Pipe(t, h)
}

// Run both sides of net/http over in-memory connections even on Go 1.24,
// where httptest.Server would require a loopback network exception.
type providerListener struct {
	pending chan net.Conn
	done    chan struct{}
	once    sync.Once
}

func (l *providerListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (l *providerListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *providerListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.pending:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func Pipe(t testing.TB, h http.HandlerFunc) *Server {
	t.Helper()
	l := &providerListener{pending: make(chan net.Conn), done: make(chan struct{})}
	s := &http.Server{Handler: h}
	stopped := make(chan error, 1)
	go func() { stopped <- s.Serve(l) }()
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		left, right := net.Pipe()
		select {
		case l.pending <- left:
			return right, nil
		case <-ctx.Done():
		case <-l.done:
		}
		left.Close()
		right.Close()
		return nil, net.ErrClosed
	}}
	stop := sync.OnceFunc(func() {
		tr.CloseIdleConnections()
		s.Close()
		if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return &Server{URL: "http://127.0.0.1", Client: &http.Client{Transport: tr, Timeout: 5 * time.Second}, Close: stop}
}
