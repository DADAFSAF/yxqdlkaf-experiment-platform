package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type middlewareTestLedger struct {
	identity MiddlewareIdentity
	reads    atomic.Int32
	revoke   int32
}

func (l *middlewareTestLedger) AuthorizeMiddleware(context.Context, contract.StartCall) (MiddlewareIdentity, error) {
	if l.reads.Add(1) == l.revoke {
		return MiddlewareIdentity{}, errInfraIdentity
	}
	return l.identity, nil
}
func (l *middlewareTestLedger) OriginalMiddleware(context.Context, contract.ControlCall) (MiddlewareIdentity, error) {
	return l.identity, nil
}

func TestInfraMiddlewareOriginalOperation(t *testing.T) {
	const parent = "0123456789abcdef0123456789abcdef"
	const handle = "11111111111111111111111111111111"
	const deploy = `{"request_key":"key2","preflight_id":"` + parent + `"}`
	const preflight = `{"request_key":"key1","instances":[{"instance_id":"cache","type":"redis","version":"8.0.5","mode":"standalone","distribution":"apt","role_bindings":{"service":["vm"]}}]}`
	const accepted = `{"id":"` + handle + `","kind":"middleware_deployment","scope":{"instance_ids":["cache"]},"preflight_id":"` + parent + `","status":"queued"}`
	const prepared = `{"id":"` + parent + `","kind":"middleware_preflight","scope":{"instance_ids":["cache"]},"status":"queued"}`
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Minute)
	orig := MiddlewareIdentity{Kind: infraDeployment, Decision: "executable", RequestKey: "key2", PreflightKey: "key1", PreflightID: parent, Instances: []string{"cache"}, Expires: until}
	for _, tc := range []struct {
		name, reply string
		want        contract.Delivery
	}{
		{"preflight", prepared, contract.Dispatched},
		{"preflight limit", prepared, contract.Dispatched},
		{"preflight oversized", "", contract.NotDispatched},
		{"deployment limit", accepted, contract.Dispatched},
		{"deploy", accepted, contract.Dispatched},
		{"disconnect", "", contract.DispatchUnknown},
		{"foreign", strings.Replace(accepted, parent, handle, 1), contract.DispatchUnknown},
		{"scope", strings.Replace(accepted, "cache", "other", 1), contract.DispatchUnknown},
		{"oversized", "", contract.NotDispatched},
		{"blocked", "", contract.NotDispatched},
		{"expired", "", contract.NotDispatched},
		{"duplicate key", "", contract.NotDispatched},
		{"revoked after dial", "", contract.NotDispatched},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := &middlewareTestLedger{identity: orig}
			path, body := deploymentPath, deploy
			switch tc.name {
			case "preflight", "preflight limit", "preflight oversized":
				path, body = "/infra/api/middleware/preflights", preflight
				ledger.identity = MiddlewareIdentity{Kind: infraPreflight, RequestKey: "key1", Instances: []string{"cache"}}
				if tc.name != "preflight" {
					body += strings.Repeat(" ", 65536-len(body))
					if tc.name == "preflight oversized" {
						body += " "
					}
				}
			case "deployment limit":
				body += strings.Repeat(" ", 8192-len(body))
			case "oversized":
				body += strings.Repeat(" ", 8193-len(body))
			case "blocked":
				ledger.identity.Decision = "blocked"
			case "expired":
				ledger.identity.Expires = time.Now().Add(-time.Second)
			case "duplicate key":
				ledger.identity.PreflightKey = "key2"
			case "revoked after dial":
				ledger.revoke = 3
			}
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				got, _ := io.ReadAll(r.Body)
				if r.Header.Get("Origin") != "http://"+r.Host || r.Method != "POST" || r.RequestURI != path || string(got) != body {
					t.Errorf("unexpected request %s %s %s", r.Method, r.RequestURI, got)
				}
				if tc.reply == "" {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						conn.Close()
					}
					return
				}
				w.WriteHeader(202)
				io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			p, err := NewInfraMiddleware(srv.URL, pool, ledger)
			if err != nil {
				t.Fatal(err)
			}
			got, err := p.Start(t.Context(), contract.StartCall{RequestID: "q", Permit: resetTestPermit{until}, Intent: contract.OperationIntent{RunID: "run", AttemptID: "a", OperationID: "o", StepKey: "step", ExternalKey: ledger.identity.RequestKey, Action: contract.ActionStart, Deadline: until, Payload: []byte(body)}})
			count := int32(1)
			if tc.want == contract.NotDispatched {
				count = 0
			}
			id := ""
			if tc.want == contract.Dispatched {
				id = handle
				if ledger.identity.Kind == infraPreflight {
					id = parent
				}
			}
			if got.Delivery != tc.want || got.Handle != id || posts.Load() != count || (err == nil) != (id != "") {
				t.Fatalf("receipt %+v error %v posts %d", got, err, posts.Load())
			}
		})
	}
	for _, status := range []string{"running", "unknown", "succeeded", "wrong identity"} {
		t.Run(status, func(t *testing.T) {
			var gets atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gets.Add(1)
				if r.Header.Get("Origin") != "" || r.Method != "GET" || r.RequestURI != deploymentPath+"/"+handle+"?type=middleware" {
					t.Errorf("unexpected %s %s", r.Method, r.RequestURI)
				}
				raw := strings.Replace(accepted, "queued", status, 1)
				if status == "wrong identity" {
					raw = strings.Replace(accepted, handle, parent, 1)
				}
				io.WriteString(w, raw)
			}))
			defer srv.Close()
			ledger := &middlewareTestLedger{identity: orig}
			ledger.identity.Handle = handle
			p, err := NewInfraMiddleware(srv.URL, pool, ledger)
			if err != nil {
				t.Fatal(err)
			}
			c := contract.ControlCall{RequestID: "read", RunID: "run", OperationID: "o", AttemptID: "a", Action: contract.ActionInspect, Deadline: until}
			for _, bad := range []string{"", parent} {
				c.Handle = bad
				if _, err := p.Control(t.Context(), c); err == nil {
					t.Fatal("accepted wrong ID")
				}
			}
			c.Handle = handle
			got, err := p.Control(t.Context(), c)
			if gets.Load() != 1 {
				t.Fatal(gets.Load())
			}
			if status == "wrong identity" {
				if err == nil || got.Snapshot != nil {
					t.Fatal(got)
				}
				return
			}
			if err != nil || got.Snapshot == nil || got.Snapshot.RemoteStatus != status || got.Snapshot.CleanupPending != got.Snapshot.Exited || got.Snapshot.Exited != (status == "succeeded") {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestMiddlewareAssessment(t *testing.T) {
	m := MiddlewareIdentity{Requests: []byte(`[{"type":"redis","version":"8.0.5","mode":"standalone","distribution":"apt","instance_id":"cache","role_bindings":{"service":["vm"]}}]`), Handle: "preflight", Instances: []string{"cache"}}
	for _, tc := range []struct{ decision, extra, want string }{
		{"executable", `,"expires_epoch":123,"execution_order":["cache"]`, "executable"},
		{"executable", `,"expires_epoch":123,"execution_order":["other"]`, "unconfirmed"},
		{"executable", "", "unconfirmed"},
		{"blocked", "", "blocked"},
		{"no_change", "", "no_change"},
		{"unknown", "", "unconfirmed"},
	} {
		raw := []byte(`{"plan":{"format":"middleware_batch","instances":{"cache":{"request":{"type":"redis","version":"8.0.5","mode":"standalone","distribution":"apt","instance_id":"cache","role_bindings":{"service":["vm"]}},"deployment_machine_hashes":{"vm":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"frozen_plan":{"units":[{"unit_id":"u","target_id":"vm"}]},"effective_inputs":{"readiness_checks":[{"name":"config","required":true}]}}},"decision":"` + tc.decision + `"` + tc.extra + `}}`)
		fact := middlewareAssessment(m, raw)
		if fact.ID != m.Handle || fact.Decision != tc.want || (fact.ExpiresEpoch == 123) != (tc.want == "executable") {
			t.Fatalf("%+v: %+v", tc, fact)
		}
	}
}

func TestMiddlewareEvidence(t *testing.T) {
	const plan = `{"format":"middleware_batch","instances":{"cache":{"request":{"type":"redis","version":"8.0.5","mode":"standalone","distribution":"apt","instance_id":"cache","role_bindings":{"service":["vm"]}},"deployment_machine_hashes":{"vm":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"frozen_plan":{"units":[{"unit_id":"u","target_id":"vm"}]},"effective_inputs":{"readiness_checks":[{"name":"config","required":true}]}}}}`
	const result = `{"instances":{"cache":{"units":[{"unit_id":"u","target_id":"vm","status":"succeeded","checks":[{"name":"config","required":true,"status":"succeeded","evidence":["config-ok"]}]}]}}}`
	m := MiddlewareIdentity{Requests: []byte(`[{"type":"redis","version":"8.0.5","mode":"standalone","distribution":"apt","instance_id":"cache","role_bindings":{"service":["vm"]}}]`), Instances: []string{"cache"}}
	m.PlanDigest = middlewarePlanDigest(m, []byte(plan))
	if middlewarePlanDigest(m, []byte(strings.Replace(plan, `"target_id":"vm"`, `"target_id":"other"`, 1))) != "" {
		t.Fatal("accepted unit outside frozen role")
	}
	if m.PlanDigest == "" {
		t.Fatal("no binding")
	}
	for _, tc := range []struct{ body, want string }{
		{result, "checks_passed"},
		{`{}`, "checks_missing"},
		{strings.Replace(result, "config-ok", "", 1), "checks_missing"},
		{strings.Replace(result, "succeeded", "failed", 1), "checks_failed"},
		{strings.Replace(result, "vm", "different", 1), "checks_missing"},
		{strings.Replace(result, "config\"", "other\"", 1), "checks_missing"},
	} {
		if got := deploymentEvidence(m, []byte(`{"plan":`+plan+`,"result":`+tc.body+"}"), "succeeded"); got != tc.want {
			t.Fatalf("%s want %s", got, tc.want)
		}
	}
}
