package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

func TestStopQueueDeliveryBoundary(t *testing.T) {
	var requests atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != "/jobs/original" {
			t.Error("wrong stop target")
		}
		switch requests.Add(1) {
		case 1:
			close(entered)
			<-release
		case 2:
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	client, err := executor.NewTaskHTTP(server.URL, pool, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p := HTTPTask{HTTP: client, Route: config.HTTPTask{Stop: "/jobs/{handle}", StopMethod: "DELETE"}}
	call := contract.ControlCall{Action: contract.ActionStop, RequestID: "first", RunID: "run", AttemptID: "attempt", OperationID: "original", Handle: "original", Deadline: time.Now().Add(5 * time.Second)}
	first := make(chan error, 1)
	go func() { _, err := p.Control(t.Context(), call); first <- err }()
	var released bool
	defer func() {
		if !released {
			close(release)
			<-first
		}
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("initial stop did not enter HTTP")
	}
	// A queued stop never entered HTTP. It says nothing about the original task.
	next := call
	next.RequestID = "queued"
	next.Deadline = time.Now().Add(60 * time.Millisecond)
	queued, err := p.Control(t.Context(), next)
	if !errors.Is(err, context.DeadlineExceeded) || queued.Delivery != contract.NotDispatched || queued.Snapshot != nil || requests.Load() != 1 {
		t.Fatalf("queued=%+v calls=%d err=%v", queued, requests.Load(), err)
	}
	close(release)
	released = true
	if err = <-first; err != nil {
		t.Fatal(err)
	}
	next.RequestID = "sent"
	next.Deadline = time.Now().Add(350 * time.Millisecond)
	sent, err := p.Control(t.Context(), next)
	if !errors.Is(err, context.DeadlineExceeded) || sent.Delivery != contract.DispatchUnknown || sent.Snapshot != nil || requests.Load() != 2 {
		t.Fatalf("sent=%+v calls=%d err=%v", sent, requests.Load(), err)
	}
}

func TestHTTPTaskRejectsPartialProof(t *testing.T) {
	for _, tc := range []struct {
		name, handle, method string
		code                 int
		trailer              string
	}{
		{"lookup", "lookup:op", "GET", 200, ""},
		{"inspect", "job", "GET", 200, ""},
		{"post_inspect", "job", "POST", 202, ""},
		{"stop", "job", "DELETE", 204, ""},
		{"partial_status", "job", "GET", 206, ""},
		{"complete", "job", "GET", 200, ""},
		{"lookup_trailer", "lookup:op", "GET", 200, "Content-Range"},
		{"inspect_trailer", "job", "GET", 200, "Content-Range"},
		{"stop_trailer", "job", "DELETE", 200, "Content-Range"},
		{"stale_nonce_trailer", "job", "GET", 200, "X-Task-Nonce"},
		{"other_instance_trailer", "job", "GET", 200, "X-Task-Instance"},
		{"unrelated_trailer", "job", "GET", 200, "X-Trace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method {
					t.Errorf("method = %s", r.Method)
				}
				w.Header().Set("X-Task-Instance", "worker")
				w.Header().Set("X-Task-Nonce", r.Header.Get("X-Task-Nonce"))
				if tc.name != "complete" && tc.code != 206 && tc.trailer == "" {
					w.Header().Set("Content-Range", "bytes 0-54/100")
				}
				w.WriteHeader(tc.code)
				if tc.trailer != "" {
					w.(http.Flusher).Flush()
					value := "stale"
					if tc.trailer == "Content-Range" {
						value = "bytes 0-54/100"
					}
					w.Header().Set(http.TrailerPrefix+tc.trailer, value)
				}
				if tc.code != 204 {
					_, _ = w.Write([]byte(`{"key":"op","id":"job","state":"done","released":true}`))
				}
			}))
			defer server.Close()
			pool, err := executor.NewStartPool(1)
			if err != nil {
				t.Fatal(err)
			}
			client, err := executor.NewTaskHTTP(server.URL, pool, "", "worker")
			if err != nil {
				t.Fatal(err)
			}
			p := HTTPTask{HTTP: client, Route: config.HTTPTask{
				Lookup: "/operations/{operation}", RequestKey: "key", Handle: "id",
				Inspect: "/jobs/{handle}", InspectMethod: tc.method, Stop: "/jobs/{handle}", StopMethod: "DELETE",
				Status: "state", Released: "released", States: map[string]string{"done": "succeeded"},
			}}
			c := contract.ControlCall{Action: contract.ActionInspect, Handle: tc.handle, OperationID: "op", Deadline: time.Now().Add(3 * time.Second)}
			if tc.method == "DELETE" {
				c.Action = contract.ActionStop
			}
			got, err := p.Control(t.Context(), c)
			if tc.name == "complete" || tc.name == "unrelated_trailer" {
				if err != nil || got.Delivery != contract.Dispatched || got.Snapshot == nil || !got.Snapshot.Reclaimed {
					t.Fatalf("lost complete proof: %+v %v", got, err)
				}
			} else if err == nil || got.Snapshot != nil || got.Delivery != contract.DispatchUnknown {
				t.Fatalf("partial reply used as proof: %+v %v", got, err)
			}
		})
	}
}

func TestHTTPTaskBodyInterruption(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"deadline", context.DeadlineExceeded},
		{"cancel", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) != 1 {
					_, _ = w.Write([]byte(`{"id":"op","state":"running"}`))
					return
				}
				_, _ = w.Write([]byte(`{"id":"op",`))
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-time.After(4 * time.Second):
					t.Error("client did not terminate the response body")
				}
			}))
			defer srv.Close()
			pool, err := executor.NewStartPool(1)
			if err != nil {
				t.Fatal(err)
			}
			client, err := executor.NewTaskHTTP(srv.URL, pool, "", "")
			if err != nil {
				t.Fatal(err)
			}
			task := HTTPTask{HTTP: client, Route: config.HTTPTask{
				Handle: "id", Inspect: "/jobs/{handle}", Status: "state", States: map[string]string{"running": "running"},
			}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			call := contract.ControlCall{Action: contract.ActionInspect, Handle: "op", OperationID: "op", Deadline: time.Now().Add(450 * time.Millisecond)}
			if tc.want == context.Canceled {
				call.Deadline = time.Now().Add(3 * time.Second)
				ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() {
					timer := time.AfterFunc(40*time.Millisecond, cancel)
					t.Cleanup(func() { timer.Stop() })
				}})
			}
			got, err := task.Control(ctx, call)
			if !errors.Is(err, tc.want) || got.Delivery != contract.DispatchUnknown || got.Snapshot != nil || calls.Load() != 1 {
				t.Errorf("delivery=%v snapshot=%v requests=%d err=%v", got.Delivery, got.Snapshot, calls.Load(), err)
			}
			call.Deadline = time.Now().Add(2 * time.Second)
			got, err = task.Control(t.Context(), call)
			if err != nil || got.Snapshot == nil || got.Snapshot.RemoteStatus != "running" || calls.Load() != 2 {
				t.Fatalf("query capacity not restored: %+v %v", got, err)
			}
		})
	}
}
