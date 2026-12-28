package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

// A routine observation blocks the only normal slot. Confirming ownership
// and reclamation must still work, without promoting any other reads.
func TestOriginalTaskConfirmationCapacity(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			blocked, release := make(chan struct{}), make(chan struct{})
			var reads, stops atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path != "/jobs/original" {
					t.Error("target drift")
					w.WriteHeader(400)
					return
				}
				if r.Method == http.MethodDelete {
					stops.Add(1)
					w.WriteHeader(204)
					return
				}
				if r.Method != method {
					t.Error("wrong inspection method")
				}
				if reads.Add(1) == 1 {
					close(blocked)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				state := "BUSY"
				if stops.Load() > 0 {
					state = "STOP"
				}
				json.NewEncoder(w).Encode(map[string]any{"job": "original", "phase": state, "released": state == "STOP"})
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
			p := HTTPTask{HTTP: client, Route: config.HTTPTask{Inspect: "/jobs/{handle}", InspectMethod: method, Stop: "/jobs/{handle}", StopMethod: "DELETE", Handle: "job", Status: "phase", Released: "released", States: map[string]string{"BUSY": "running", "STOP": "cancelled"}}}
			call := contract.ControlCall{RunID: "run", StepKey: "task", AttemptID: "attempt", OperationID: "original", Handle: "original", RequestID: "ordinary", Action: contract.ActionInspect, Deadline: time.Now().Add(8 * time.Second)}
			finished := make(chan error, 1)
			go func() { _, err := p.Control(t.Context(), call); finished <- err }()
			defer func() {
				close(release)
				if e := <-finished; e != nil {
					t.Error(e)
				}
			}()
			select {
			case <-blocked:
			case <-time.After(4 * time.Second):
				t.Fatal("missing initial query")
			}
			ordinary := call
			ordinary.RequestID = "other-read"
			ordinary.Deadline = time.Now().Add(80 * time.Millisecond)
			if r, e := p.Control(t.Context(), ordinary); !errors.Is(e, context.DeadlineExceeded) || r.Delivery != contract.NotDispatched || reads.Load() != 1 {
				t.Fatalf("ordinary query borrowed a reserved slot: %+v %v", r, e)
			}
			check := call
			check.RequestID = "locate"
			check.CleanupDeadline = time.Now().Add(2 * time.Second)
			check.Deadline = check.CleanupDeadline
			before, e := p.Control(t.Context(), check)
			if e != nil || before.Snapshot == nil || before.Snapshot.RemoteStatus != "running" {
				t.Fatalf("ownership confirmation blocked: %+v %v", before, e)
			}
			stop := check
			stop.Action, stop.RequestID = contract.ActionStop, "stop"
			if r, e := p.Control(t.Context(), stop); e != nil || r.Delivery != contract.Dispatched || r.Snapshot != nil {
				t.Fatalf("stop acceptance: %+v %v", r, e)
			}
			check.RequestID = "confirm"
			after, e := p.Control(t.Context(), check)
			if e != nil || after.Snapshot == nil || !after.Snapshot.Reclaimed || reads.Load() != 3 || stops.Load() != 1 {
				t.Fatalf("missing release evidence: %+v %v", after, e)
			}
		})
	}
}
