package executor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestHTTPTaskControlLanes(t *testing.T) {
	var reads, stops atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			if reads.Add(1) == 1 {
				close(entered)
				<-release
			}
		case "DELETE":
			stops.Add(1)
		default:
			t.Error("unexpected request")
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	defer close(release)
	pool, err := NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewTaskHTTP(srv.URL, pool, "", "")
	if err != nil {
		t.Fatal(err)
	}
	query := contract.ControlCall{Action: contract.ActionInspect, Handle: "op", Deadline: time.Now().Add(4 * time.Second)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := client.InspectGet(ctx, query, "/wait", nil); done <- e }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("query never started")
	}
	short := query
	short.Deadline = time.Now().Add(40 * time.Millisecond)
	if _, err = client.InspectGet(ctx, short, "/queued", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	stop := query
	stop.Action = contract.ActionStop
	if _, err = client.StopTask(ctx, stop, "DELETE", "/stop"); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || reads.Load() != 1 || stops.Load() != 1 {
		t.Fatal(err, reads.Load(), stops.Load())
	}
}

func TestHTTPPartialStartRemainsUnknown(t *testing.T) {
	checkPartialStart(t, false)
}

func TestHTTPPartialStartTrailer(t *testing.T) {
	checkPartialStart(t, true)
}

func checkPartialStart(t *testing.T, trailer bool) {
	t.Helper()
	var posts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		if !trailer {
			w.Header().Set("Content-Range", "bytes 0-11/36")
		}
		w.WriteHeader(http.StatusAccepted)
		if trailer {
			w.(http.Flusher).Flush()
			w.Header().Set(http.TrailerPrefix+"Content-Range", "bytes 0-11/36")
		}
		_, _ = w.Write([]byte(`{"id":"job"}`))
	}))
	defer s.Close()
	pool, err := NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewTaskHTTP(s.URL, pool, "", "")
	if err != nil {
		t.Fatal(err)
	}
	permit := proxyPermit{harnessTestPermit{time.Now().Add(3 * time.Second)}, make(chan struct{})}
	receipt, raw, err := client.StartTask(t.Context(), contract.StartCall{Permit: permit}, "/jobs", []byte("{}"))
	if err == nil || errors.Is(err, contract.ErrEngineUnavailable) || receipt.Delivery != contract.DispatchUnknown || raw.Status != 0 || len(raw.Body) != 0 || posts.Load() != 1 {
		t.Fatalf("delivery=%v status=%d err=%v requests=%d", receipt.Delivery, raw.Status, err, posts.Load())
	}
}
