package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dispatch"
)

func TestAlternateLatencyControls(t *testing.T) {
	files := fstest.MapFS{}
	for _, name := range []string{"capabilities/network-latency-v1.yaml", "providers/toxiproxy-v1.yaml"} {
		b, err := os.ReadFile("../../catalog/" + name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: b}
		if strings.HasPrefix(name, "providers/") {
			files["providers/other.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(string(b), "id: toxiproxy", "id: other", 1) + "\n  startupDisabledReason: maintenance\n")}
		}
	}
	dir, err := catalog.Load(files, catalog.Registry{Adapters: []string{capability.LatencyAdapter}, Providers: []string{capability.ToxiproxyImplementation}, Executors: []string{capability.ProxyExecutor}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bootstrap.ExecutionPolicies(dir); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	target := config.LatencyTarget{ProxyName: "test", Direction: "downstream", Control: &config.ProxyControl{BaseURL: server.URL, Listen: "127.0.0.1:9001", Upstream: "127.0.0.1:9002"}}
	bindings := map[dispatch.Binding]dispatch.ProviderBinding{}
	if err = registerLatency(dir, []config.LatencyTarget{target}, bindings, bootstrap.RetainedControls{}); err != nil {
		t.Fatal(err)
	}
	if len(bindings) != 2 || calls.Load() != 0 {
		t.Fatal("expected two original control paths and no requests")
	}
	for _, p := range dir.ProvidersFor(capability.NetworkLatencyRef) {
		b, err := bootstrap.LatencyBinding(target, p)
		if err != nil {
			t.Fatal(err)
		}
		route := bindings[dispatch.Binding{Provider: b.ProviderImplementation, Executor: b.ExecutorImplementation, Digest: b.ContractDigest}]
		if route.Control == nil || route.OutageStop == nil {
			t.Fatal("lost original controls for", p.Metadata)
		}
	}
}
