package main

import (
	"net/http"
	"os"
	"testing"
	"testing/fstest"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func TestCatalogContract(t *testing.T) {
	directory, err := bootstrap.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.ComparisonExecutionSettings{}
	settings := &config.ComparisonSettings{Execution: cfg}
	deployment := &config.PreviewSettings{Comparison: settings}
	mux := http.NewServeMux()
	if err := transport.RegisterPreview(mux, directory, retryPreview{deployment: deployment}, 100, false); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"q=%zz", "category=%ff", "category=load&category=data", "tag=http&tag=%zz", "tag=%00", "tag=+", "q=a&q=b", "tags=http", "limit=1&limit=2", "offset=", "limit="} {
		t.Run(query, func(t *testing.T) { replayCall(t, mux, "capabilities?"+query, "", nil, 400, nil) })
	}
	type item struct {
		Metadata    contract.Ref
		Unavailable bool
		Reason      string `json:"unavailable_reason"`
	}
	var page struct{ Items []item }
	replayCall(t, mux, "capabilities?tag=http&tag=k6&offset=0&limit=100", "", nil, 200, &page)
	if len(page.Items) != 1 || page.Items[0].Metadata.ID != "load.http" {
		t.Fatalf("tag intersection: %+v", page)
	}
	check := func(ref contract.Ref, want string) {
		t.Helper()
		var detail item
		replayCall(t, mux, "capabilities/"+ref.ID+"/versions/"+ref.Version, "", nil, 200, &detail)
		if detail.Metadata != ref || detail.Reason != want || detail.Unavailable != (want != "") {
			t.Fatalf("%v: got %+v, want %q", ref, detail, want)
		}
		page.Items = nil
		replayCall(t, mux, "capabilities", "", nil, 200, &page)
		for _, v := range page.Items {
			if v.Metadata == ref {
				if v != detail {
					t.Fatalf("list %+v != detail %+v", v, detail)
				}
				return
			}
		}
		t.Fatalf("missing %v", ref)
	}
	for _, id := range []string{"infra.middleware.preflight", "infra.middleware.deploy"} {
		ref := contract.Ref{ID: id, Version: "v1"}
		check(ref, "middleware_not_registered")
		deployment.Middleware = []config.MiddlewareRoute{{}}
		check(ref, "middleware_preview_only")
		deployment.MiddlewareExecution = true
		check(ref, "")
		deployment.MiddlewareExecution = false
		deployment.Middleware = nil
	}
	check(capability.HarnessTaskRef, "harness_not_registered")
	check(capability.HTTPLoadRef, "load_not_registered")
	check(capability.NetworkLatencyRef, "latency_not_registered")
	check(contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, "traffic_not_registered")
	check(contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}, "traffic_not_registered")
	check(capability.ComparisonRef, "comparison_not_registered")
	check(capability.GeneratorRef, "comparison_not_registered")
	deployment.Harness = &config.HarnessSettings{Targets: []config.HarnessTarget{{}}}
	check(capability.HarnessTaskRef, "")
	settings.Targets = []config.ComparisonTarget{{}}
	check(capability.GeneratorRef, "generator_not_registered")
	settings.Targets = []config.ComparisonTarget{{GeneratorSHA256: "a"}}
	cfg.DisabledGenerators = map[string]bool{"a": true}
	check(capability.GeneratorRef, "generator_unavailable")
	check(capability.ComparisonRef, "")
	settings.Targets = append(settings.Targets, config.ComparisonTarget{GeneratorSHA256: "b"})
	check(capability.GeneratorRef, "")
	cfg.Unavailable = true
	check(capability.GeneratorRef, "comparison_runtime_unavailable")
	check(capability.ComparisonRef, "comparison_runtime_unavailable")
}

func TestCatalogDisabledProvider(t *testing.T) {
	files := fstest.MapFS{}
	for _, name := range []string{"capabilities/http-record-v1.yaml", "providers/mitmdump-v1.yaml"} {
		data, err := os.ReadFile("../../catalog/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "providers/mitmdump-v1.yaml" {
			data = append(data, []byte("\n  startupDisabledReason: control only\n")...)
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	directory, err := catalog.Load(files, catalog.Registry{Adapters: []string{"http-traffic-record"}, Providers: []string{"mitmdump"}, Executors: []string{"local-process"}, DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	if err := transport.RegisterPreview(mux, directory, nil, 100, true); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Unavailable bool
		Reason      string                                 `json:"unavailable_reason"`
		Disabled    []struct{ ID, Version, Reason string } `json:"disabled_providers"`
	}
	replayCall(t, mux, "capabilities/traffic.http.record/versions/v1", "", nil, 200, &got)
	if !got.Unavailable || got.Reason != "providers_disabled" || len(got.Disabled) != 1 || got.Disabled[0].ID != "mitmdump" || got.Disabled[0].Version != "v1" || got.Disabled[0].Reason != "control only" {
		t.Fatalf("disabled provider: %+v", got)
	}
}
