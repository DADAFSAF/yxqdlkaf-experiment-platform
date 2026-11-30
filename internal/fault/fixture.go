// Package fault implements the platform-owned HTTP test fixture.
package fault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

const probePath = "/probe"

// Fixture serves a single isolated HTTP route on an ephemeral IPv4 loopback port.
type Fixture struct {
	listener net.Listener
	server   *http.Server
	client   *http.Client
	mu       sync.Mutex
	owner    string
	expires  time.Time
}

// Listen starts a fresh fixture. The caller owns its shutdown.
func Listen() (*Fixture, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for HTTP fixture: %w", err)
	}
	f := &Fixture{
		listener: listener,
		client: &http.Client{
			Transport:     &http.Transport{DisableKeepAlives: true},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+probePath, f.respond)
	f.server = &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second}
	go func() {
		if err := f.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("HTTP fixture stopped", "error", err)
		}
	}()
	return f, nil
}

func (f *Fixture) respond(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	unavailable := f.owner != "" && time.Now().Before(f.expires)
	f.mu.Unlock()
	if unavailable {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// Enable installs a rule belonging to one run with an independent expiration.
func (f *Fixture) Enable(runID string, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owner != "" {
		return fmt.Errorf("fixture already has a rule owner")
	}
	f.owner = runID
	f.expires = time.Now().Add(ttl)
	return nil
}

// Disable removes only this run's rule. Repeated removal of that rule is safe.
func (f *Fixture) Disable(runID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owner != "" && f.owner != runID {
		return fmt.Errorf("fixture rule has a different owner")
	}
	f.owner = ""
	f.expires = time.Time{}
	return nil
}

// Probe makes a fresh HTTP request to the same platform-owned route every time.
func (f *Fixture) Probe(ctx context.Context) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+f.listener.Addr().String()+probePath, nil)
	if err != nil {
		return 0, fmt.Errorf("create fixture probe: %w", err)
	}
	res, err := f.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("send fixture probe: %w", err)
	}
	defer res.Body.Close()
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		return 0, fmt.Errorf("read fixture probe: %w", err)
	}
	return res.StatusCode, nil
}

// Close stops the HTTP fixture and releases its listener.
func (f *Fixture) Close() error {
	return f.server.Close()
}
