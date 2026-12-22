package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type resetTestPermit struct{ deadline time.Time }

func (p resetTestPermit) Deadline() time.Time                               { return p.deadline }
func (resetTestPermit) Done() <-chan struct{}                               { return nil }
func (resetTestPermit) Check(context.Context, contract.StartIdentity) error { return nil }
func (resetTestPermit) Claim(context.Context, contract.StartIdentity) error { return nil }
func (resetTestPermit) LaunchAtBoundary(_ context.Context, _ contract.StartIdentity, f func() error) error {
	return f()
}

func TestInfraResetAcceptance(t *testing.T) {
	const handle = "0123456789abcdef0123456789abcdef"
	const accepted = `{"run_id":"` + handle + `"}`
	const request = `{"action":"reset","machine_id":"vm-1"}`
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, request, reply string
		status               int
		want                 contract.Delivery
	}{
		{"accepted", request, accepted, 202, contract.Dispatched},
		{"wrong status", request, accepted, 200, contract.DispatchUnknown},
		{"redirect", request, accepted, 307, contract.DispatchUnknown},
		{"duplicate", request, `{"run_id":"bad","run_id":"` + handle + `"}`, 202, contract.DispatchUnknown},
		{"invalid handle", request, `{"run_id":"abc"}`, 202, contract.DispatchUnknown},
		{"extra key", request, `{"run_id":"` + handle + `","status":"ready"}`, 202, contract.DispatchUnknown},
		{"mount", `{"machine_id":"vm-1","action":"check_mount"}`, accepted, 202, contract.NotDispatched},
		{"bad machine", `{"machine_id":"../vm","action":"reset"}`, accepted, 202, contract.NotDispatched},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Origin") != "http://"+r.Host {
					t.Error("reset missing registered console origin")
				}
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.reply))
			}))
			defer srv.Close()
			p, err := NewInfraReset(srv.URL+"/", pool)
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(3 * time.Second)
			call := contract.StartCall{RequestID: "req", Permit: resetTestPermit{deadline}, Intent: contract.OperationIntent{
				Action: contract.ActionStart, RunID: "run", StepKey: "load", AttemptID: "attempt", OperationID: "reset", Deadline: deadline, Payload: []byte(tc.request)}}
			got, err := p.Start(t.Context(), call)
			var want string
			posts := int32(1)
			if tc.want == contract.Dispatched {
				want = handle
			}
			if tc.want == contract.NotDispatched {
				posts = 0
			}
			if got.Delivery != tc.want || got.Handle != want || got.ObservedAt.IsZero() || calls.Load() != posts || (err == nil) != (want != "") {
				t.Fatalf("reply=%+v err=%v calls=%d", got, err, calls.Load())
			}
		})
	}
}

func TestInfraResetResult(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"status":"ready"}`, "ready"},
		{`{"status":"pending"}`, "pending"},
		{`{"status":"failed","reason":"missing","remote_http_status":500}`, "failed"},
		{`{"status":"missing"}`, "missing"},
		{`{"status":"ready","reason":"failure"}`, ""},
		{`{"status":"ready","mount_status":{}}`, ""},
		{`{"status":"pending","status":"ready"}`, ""},
		{`{"status":"failed","\u0073tatus":"ready"}`, ""},
		{`{"status":"ready"}{}`, ""},
		{`{"status":"ready","run_id":"other"}`, ""},
		{`{"status":null}`, ""},
		{`{"status":"running"}`, ""},
	} {
		got, ok := resetStatus(uniqueObjectFields([]byte(tc.body)))
		if ok != (tc.want != "") || ok && got != tc.want {
			t.Errorf("%s: status=%q ok=%v", tc.body, got, ok)
		}
	}
}

func TestInfraResetControlIsReadOnly(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		if r.Header.Get("Origin") != "http://"+r.Host {
			t.Error("result query missing registered console origin")
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	}))
	defer srv.Close()
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewInfraReset(srv.URL, pool)
	if err != nil {
		t.Fatal(err)
	}
	c := contract.ControlCall{Action: contract.ActionInspect, Handle: "0123456789abcdef0123456789abcdef", Deadline: time.Now().Add(time.Second),
		Binding: []byte(`{"request":{"machine":{"id":"vm-1","version":"v1"}}}`)}
	for _, change := range []func(*contract.ControlCall){
		func(q *contract.ControlCall) { q.Action = contract.ActionStop },
		func(q *contract.ControlCall) { q.Handle = "" }, func(q *contract.ControlCall) { q.Binding = nil },
	} {
		invalid := c
		change(&invalid)
		receipt, err := p.Control(t.Context(), invalid)
		if err == nil || receipt.Snapshot != nil || receipt.Delivery != contract.NotDispatched || posts.Load() != 0 {
			t.Fatalf("invalid query reached Infra: %+v", receipt)
		}
	}
	receipt, err := p.Control(t.Context(), c)
	if err == nil || receipt.Delivery != contract.DispatchUnknown || receipt.Snapshot != nil || posts.Load() != 1 {
		t.Fatalf("accepted wrong HTTP status: %+v", receipt)
	}
}

func TestMountResultRequiresProbeEvidence(t *testing.T) {
	const root = `{"target":"/","exists":true,"lvm":true,"source":"/dev/test","fstype":"ext4","uuid":"abc"}`
	raw := `{"status":"ready","mount_status":{"status":"separate_lvm","checked_at":"2026-12-20T11:00:00Z","health":{"status":"healthy"},"mounts":{"/":` + root + `}}}`
	m, ok := mountResult(uniqueObjectFields([]byte(raw)))
	if !ok || m.Status != "separate_lvm" || !m.RootLVM || m.RootUUID != "abc" {
		t.Fatalf("missing actual root facts: %+v", m)
	}
	for _, invalid := range []string{
		`{"status":"ready"}`,
		strings.Replace(raw, `"lvm":true`, `"lvm":true,"lvm":false`, 1),
		strings.Replace(raw, `"exists":true`, `"exists":false`, 1),
		strings.Replace(raw, "2026-12-20T11:00:00Z", "yesterday", 1),
		strings.Replace(raw, "healthy", "unknown", 1),
	} {
		if _, ok := mountResult(uniqueObjectFields([]byte(invalid))); ok {
			t.Error("incomplete or ambiguous probe accepted")
		}
	}
}
