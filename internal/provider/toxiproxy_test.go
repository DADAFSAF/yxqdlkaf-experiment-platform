package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	for _, tc := range []string{"other upstream", "other version", "same name different latency", "null list", "missing proxy", "redirect", "changed binding", "other attempt"} {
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
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "example", "listen": "127.0.0.1:6000", "enabled": true, "upstream": up, "toxics": rules})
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
