package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestProxyStopRequiresOriginalRoute(t *testing.T) {
	for _, tc := range []string{"duplicate route", "duplicate list", "aliased list", "duplicate rule", "duplicate attribute", "null jitter", "near full strength", "other upstream", "other version", "duplicate version", "ambiguous version", "same name different latency", "null list", "missing proxy", "redirect", "changed binding", "other attempt"} {
		t.Run(tc, func(t *testing.T) {
			var deletes, redirects atomic.Int32
			b := planner.ExecutionBinding{ContractDigest: "original", HandleScope: "proxy-rule",
				ProviderImplementation: contract.Ref{ID: capability.ToxiproxyImplementation, Version: "v1"}, ExecutorImplementation: contract.Ref{ID: capability.ProxyExecutor, Version: "v1"}}
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			call := contract.ControlCall{RequestID: "stop", RunID: "run", StepKey: "delay", OperationID: "op", AttemptID: "one", BindingDigest: b.ContractDigest, Binding: raw,
				Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, Action: contract.ActionStop, Deadline: time.Now().Add(2 * time.Second)}
			call.Handle = capability.LatencyRule(call.ExecutionCall(), 100)
			if tc == "changed binding" {
				call.Binding = []byte("{}")
			}
			if tc == "other attempt" {
				call.AttemptID = "two"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					deletes.Add(1)
					w.WriteHeader(204)
					return
				}
				if r.URL.Path == "/version" {
					if tc == "duplicate version" || tc == "ambiguous version" {
						key := "version"
						if tc == "ambiguous version" {
							key = "Version"
						}
						_, _ = w.Write([]byte(`{"version":"wrong","` + key + `":"2.13.0"}`))
						return
					}
					v := "2.13.0"
					if tc == "other version" {
						v = "other"
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"version": v})
					return
				}
				if r.URL.Path == "/other" {
					redirects.Add(1)
					return
				}
				if tc == "redirect" {
					http.Redirect(w, r, "/other", 307)
					return
				}
				if tc == "missing proxy" {
					http.NotFound(w, r)
					return
				}
				attrs := map[string]int64{"latency": 100, "jitter": 0}
				if tc == "same name different latency" {
					attrs["latency"] = 300
				}
				rules := []proxyToxic{{Name: call.Handle, Type: "latency", Stream: "downstream", Toxicity: 1, Attributes: attrs}}
				if tc == "null list" {
					rules = nil
				}
				up := "127.0.0.1:7000"
				if tc == "other upstream" {
					up = "127.0.0.1:8000"
				}
				data, err := json.Marshal(map[string]any{"name": "example", "listen": "127.0.0.1:6000", "enabled": true, "upstream": up, "toxics": rules})
				if err != nil {
					t.Error(err)
					return
				}
				body := string(data)
				switch tc {
				case "duplicate route":
					body = strings.Replace(body, `"upstream":`, `"upstream":"other","upstream":`, 1)
				case "duplicate list":
					body = body[:len(body)-1] + `,"tox\u0069cs":[]}`
				case "aliased list":
					body = body[:len(body)-1] + `,"Toxics":[]}`
				case "duplicate rule":
					body = strings.Replace(body, `"type":`, `"type":"other","type":`, 1)
				case "duplicate attribute":
					body = strings.Replace(body, `"latency":`, `"latency":500,"latency":`, 1)
				case "near full strength":
					body = strings.Replace(body, `"toxicity":1`, `"toxicity":0.99999999999999999`, 1)
				case "null jitter":
					body = strings.Replace(body, `"jitter":0`, `"jitter":null`, 1)
				}
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			pool, err := executor.NewStartPool(1)
			if err != nil {
				t.Fatal(err)
			}
			p, err := NewToxiproxy(config.LatencyTarget{ProxyName: "example", Direction: "downstream", ToolVersion: "2.13.0", MaxLatencyMS: 200,
				Control: &config.ProxyControl{BaseURL: srv.URL, Listen: "127.0.0.1:6000", Upstream: "127.0.0.1:7000"}}, b, pool)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := p.Control(t.Context(), call)
			if err == nil || receipt.Snapshot != nil || deletes.Load() != 0 || redirects.Load() != 0 {
				t.Fatalf("unsafe stop %+v err=%v", receipt, err)
			}
		})
	}
}

func TestProxyRuleExactStrength(t *testing.T) {
	want := proxyToxic{Name: "rule", Type: "latency", Stream: "downstream", Toxicity: 1, Attributes: map[string]int64{"latency": 100, "jitter": 0}}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value string
		equal bool
	}{
		{"1", true}, {"1.0", true}, {"10e-1", true}, {"0.99999999999999999", false}, {"1.00000000000000001", false}, {`"1"`, false}, {"null", false},
	} {
		body := strings.Replace(string(raw), `"toxicity":1`, `"toxicity":`+tc.value, 1)
		if matchesProxyRule([]byte(body), want) != tc.equal {
			t.Errorf("incorrect match for strength %s", tc.value)
		}
	}
}

func TestProxyRechecksRuleAfterInterruptedDelete(t *testing.T) {
	b := planner.ExecutionBinding{ContractDigest: "frozen", HandleScope: "proxy-rule",
		ProviderImplementation: contract.Ref{ID: capability.ToxiproxyImplementation, Version: "v1"},
		ExecutorImplementation: contract.Ref{ID: capability.ProxyExecutor, Version: "v1"}}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	call := contract.ControlCall{RequestID: "stop", RunID: "run", StepKey: "delay", AttemptID: "first", OperationID: "op",
		Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, BindingDigest: b.ContractDigest, Binding: raw,
		Action: contract.ActionStop, Deadline: time.Now().Add(5 * time.Second)}
	call.Handle = capability.LatencyRule(call.ExecutionCall(), 100)
	entered, release := make(chan struct{}), make(chan struct{})
	var deletes atomic.Int32
	var absent atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if deletes.Add(1) == 1 {
				close(entered)
				<-release
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"version":"2.13.0"}`))
			return
		}
		strength := "1.00"
		if deletes.Load() != 0 {
			strength = "0.99999999999999999"
		}
		rules := `[{"name":"` + call.Handle + `","type":"latency","stream":"downstream","toxicity":` + strength + `,"attributes":{"latency":100,"jitter":0}}]`
		if absent.Load() {
			rules = "[]"
		}
		_, _ = w.Write([]byte(`{"name":"test","enabled":true,"listen":"127.0.0.1:6000","upstream":"127.0.0.1:7000","toxics":` + rules + `}`))
	}))
	defer srv.Close()
	defer close(release)
	reopen := func() *Toxiproxy {
		pool, err := executor.NewStartPool(1)
		if err != nil {
			t.Fatal(err)
		}
		p, err := NewToxiproxy(config.LatencyTarget{ProxyName: "test", Direction: "downstream", ToolVersion: "2.13.0", MaxLatencyMS: 200,
			Control: &config.ProxyControl{BaseURL: srv.URL, Listen: "127.0.0.1:6000", Upstream: "127.0.0.1:7000"}}, b, pool)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := reopen()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan contract.ControlReceipt, 1)
	go func() { rc, _ := p.Control(ctx, call); result <- rc }()
	select {
	case <-entered:
	case rc := <-result:
		t.Fatalf("original DELETE was not attempted: %+v", rc)
	case <-time.After(5 * time.Second):
		t.Fatal("original DELETE stalled")
	}
	expired := call
	expired.RequestID, expired.Deadline = "expired", time.Now().Add(-time.Second)
	if rc, err := p.Control(t.Context(), expired); !errors.Is(err, context.DeadlineExceeded) || rc.Delivery != contract.NotDispatched {
		t.Fatalf("expired concurrent stop: %+v %v", rc, err)
	}
	cancel()
	if rc := <-result; rc.Delivery != contract.DispatchUnknown || rc.Snapshot == nil || rc.Snapshot.ProxyRuleMatchedAt == nil || rc.Snapshot.RemoteStatus != "" {
		t.Fatalf("interruption lost the match or falsely confirmed deletion: %+v", rc)
	}
	// A fresh provider can only act on the current exact rule, never on a cached match.
	fresh := reopen()
	retry := call
	retry.RequestID = "recheck"
	if rc, err := fresh.Control(t.Context(), retry); err == nil || rc.Snapshot != nil || deletes.Load() != 1 {
		t.Fatalf("changed rule was deleted after recovery: %+v %v", rc, err)
	}
	absent.Store(true)
	retry.Action, retry.RequestID = contract.ActionInspect, "verify"
	if rc, err := fresh.Control(t.Context(), retry); err != nil || rc.Snapshot == nil || rc.Snapshot.RemoteStatus != capability.ProxyRuleAbsent || deletes.Load() != 1 {
		t.Fatalf("independent absence check: %+v %v", rc, err)
	}
}
