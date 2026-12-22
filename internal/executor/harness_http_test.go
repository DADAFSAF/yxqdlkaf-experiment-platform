package executor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	harness "github.com/DADAFSAF/yxqdlkaf-agent-harness/clients/go"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type harnessTestPermit struct{ deadline time.Time }

func (p harnessTestPermit) Deadline() time.Time                               { return p.deadline }
func (harnessTestPermit) Done() <-chan struct{}                               { return nil }
func (harnessTestPermit) Check(context.Context, contract.StartIdentity) error { return nil }
func (harnessTestPermit) Claim(context.Context, contract.StartIdentity) error { return nil }

func TestHarnessLostResponseDoesNotReplay(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var starts, stops atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/tasks":
			key := r.Header.Get("Idempotency-Key")
			if key == "warm-001" {
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"run_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","status":"running"}`)
				return
			}
			if key != "lost-001" {
				t.Errorf("unexpected submission key %q", key)
			}
			starts.Add(1)
		case "POST /v1/tasks/" + id + "/cancel":
			stops.Add(1)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer server.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(strings.Repeat("x", 40)), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := NewHarnessHTTP(config.HarnessSettings{BaseURL: server.URL, TokenFile: token})
	if err != nil {
		t.Fatal(err)
	}
	submit := func(key string) (contract.Delivery, error) {
		call := contract.StartCall{Intent: contract.OperationIntent{ExternalKey: key}, Permit: harnessTestPermit{time.Now().Add(5 * time.Second)}}
		_, delivery, err := h.Submit(t.Context(), call, harness.SubmitRequest{ProfileRef: "fixture"})
		return delivery, err
	}
	warm := func() {
		t.Helper()
		if delivery, err := submit("warm-001"); err != nil || delivery != contract.Dispatched {
			t.Fatalf("warmup: %v %v", delivery, err)
		}
	}
	warm()
	if delivery, err := submit("lost-001"); err == nil || delivery != contract.DispatchUnknown || starts.Load() != 1 {
		t.Errorf("lost submission response: delivery=%v err=%v received=%d", delivery, err, starts.Load())
	}
	warm()
	if _, err := h.Cancel(t.Context(), id); err == nil || stops.Load() != 1 {
		t.Errorf("lost cancellation response: err=%v received=%d", err, stops.Load())
	}
}

func TestHarnessCapacity(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var posts, reads, stops atomic.Int32
	started, reading, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET":
			if reads.Add(1) == 1 {
				close(reading)
				<-release
			}
		case r.URL.Path == "/v1/tasks":
			if posts.Add(1) == 1 {
				close(started)
				<-release
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			stops.Add(1)
			w.WriteHeader(http.StatusAccepted)
		}
		_, _ = io.WriteString(w, `{"run_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","status":"running"}`)
	}))
	defer server.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(strings.Repeat("x", 40)), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := NewHarnessHTTP(config.HarnessSettings{BaseURL: server.URL, TokenFile: token})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	submit := func(key string, d time.Duration) (contract.Delivery, error) {
		call := contract.StartCall{Intent: contract.OperationIntent{ExternalKey: key}, Permit: harnessTestPermit{time.Now().Add(d)}}
		_, delivery, err := h.Submit(ctx, call, harness.SubmitRequest{ProfileRef: "fixture"})
		return delivery, err
	}
	done := make(chan error, 2)
	go func() { _, err := submit("hold-001", 4*time.Second); done <- err }()
	go func() { _, err := h.Get(ctx, id); done <- err }()
	for _, arrived := range []chan struct{}{started, reading} {
		select {
		case <-arrived:
		case <-ctx.Done():
			t.Fatal("blocked call did not enter")
		}
	}
	if delivery, err := submit("wait-001", 20*time.Millisecond); delivery != contract.NotDispatched || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued submission %s %v", delivery, err)
	}
	brief, end := context.WithTimeout(ctx, 20*time.Millisecond)
	defer end()
	if _, err := h.Get(brief, id); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued inspection %v", err)
	}
	if _, err := h.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 1 || reads.Load() != 1 || stops.Load() != 1 {
		t.Fatal("capacity or stop isolation violated")
	}
	unblock()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if delivery, err := submit("next-001", time.Second); delivery != contract.Dispatched || err != nil {
		t.Fatalf("slot not released after acceptance %v %v", delivery, err)
	}
}
