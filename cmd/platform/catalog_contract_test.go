package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func TestFrozenEligibility(t *testing.T) {
	for _, flag := range []planner.Eligibility{"", planner.PreviewOnly, "unknown", planner.Executable} {
		e := planner.Execution{Eligibility: flag}
		err := requireExecutable(e)
		if flag == planner.Executable && err != nil || flag != planner.Executable && !errors.Is(err, runtime.ErrUnsupportedPlan) {
			t.Fatalf("eligibility %q: %v", flag, err)
		}
		if flag == "" {
			raw, err := json.Marshal(e)
			if err != nil || strings.Contains(string(raw), "eligibility") {
				t.Fatal("legacy digest payload changed")
			}
		}
	}
}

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
		PreviewOnly bool `json:"preview_only"`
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
		if detail.PreviewOnly != strings.HasSuffix(want, "_preview_only") || detail.Metadata != ref || detail.Reason != want || detail.Unavailable != (want != "") {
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
	for _, id := range []string{"infra.middleware.preflight", "infra.middleware.deploy", capability.HarnessTaskRef.ID} {
		replayCall(t, mux, "capabilities/"+id+"/versions/v1", "", nil, 404, nil)
	}
	check(capability.HTTPTaskRef, "http_task_not_registered")
	check(capability.HTTPLoadRef, "load_not_registered")
	check(capability.NetworkLatencyRef, "latency_not_registered")
	deployment.Load = &config.LoadSettings{Targets: []config.LoadTarget{{}}}
	check(capability.HTTPLoadRef, "load_preview_only")
	deployment.Load.Execution = &config.LoadExecutionSettings{}
	check(capability.HTTPLoadRef, "")
	if got := (retryPreview{deployment: deployment, noRuntime: true}).UnavailableReason(capability.HTTPLoadRef); got != "runtime_preview_only" {
		t.Fatalf("no runtime: %q", got)
	}
	deployment.LatencyTargets = []config.LatencyTarget{{}}
	check(capability.NetworkLatencyRef, "latency_preview_only")
	deployment.LatencyTargets[0].Control = &config.ProxyControl{}
	deployment.Load.Targets[0].ID = "load"
	check(capability.NetworkLatencyRef, "latency_preview_only")
	deployment.LatencyTargets[0].LoadTarget = deployment.Load.Targets[0].Registration
	check(capability.NetworkLatencyRef, "")
	deployment.Load.Execution.Unavailable = true
	check(capability.NetworkLatencyRef, "latency_preview_only")
	deployment.Load.Execution.Unavailable = false
	check(contract.Ref{ID: capability.HTTPRecordID, Version: "v1"}, "traffic_not_registered")
	check(contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}, "traffic_not_registered")
	check(capability.ComparisonRef, "comparison_not_registered")
	check(capability.GeneratorRef, "comparison_not_registered")
	deployment.Harness = &config.HarnessSettings{Targets: []config.HarnessTarget{{}}}
	replayCall(t, mux, "capabilities/"+capability.HarnessTaskRef.ID+"/versions/v1", "", nil, 404, nil)
	settings.Targets = []config.ComparisonTarget{{}}
	check(capability.GeneratorRef, "generator_not_registered")
	settings.Targets = []config.ComparisonTarget{{GeneratorSHA256: "a"}}
	settings.Execution = nil
	check(capability.ComparisonRef, "comparison_preview_only")
	check(capability.GeneratorRef, "comparison_preview_only")
	settings.Execution = cfg
	deployment.Targets = []config.HTTPTarget{{}}
	for _, id := range []string{capability.HTTPRecordID, capability.HTTPReplayID} {
		check(contract.Ref{ID: id, Version: "v1"}, "traffic_preview_only")
	}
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
		Providers   []contract.Ref                         `json:"providers"`
		Disabled    []struct{ ID, Version, Reason string } `json:"disabled_providers"`
	}
	replayCall(t, mux, "capabilities/traffic.http.record/versions/v1", "", nil, 200, &got)
	if len(got.Providers) != 1 || got.Providers[0] != (contract.Ref{ID: "mitmdump", Version: "v1"}) {
		t.Fatalf("missing provider: %+v", got)
	}
	if !got.Unavailable || got.Reason != "providers_disabled" || len(got.Disabled) != 1 || got.Disabled[0].ID != "mitmdump" || got.Disabled[0].Version != "v1" || got.Disabled[0].Reason != "control only" {
		t.Fatalf("disabled provider: %+v", got)
	}
	alt := strings.Replace(string(files["providers/mitmdump-v1.yaml"].Data), "id: mitmdump,", "id: alternate,", 1)
	files["providers/alternate.yaml"] = &fstest.MapFile{Data: []byte(strings.Split(alt, "  startupDisabledReason:")[0])}
	directory, err = catalog.Load(files, catalog.Registry{Adapters: []string{"http-traffic-record"}, Providers: []string{"mitmdump"}, Executors: []string{"local-process"}, DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}}})
	if err != nil {
		t.Fatal(err)
	}
	mux = http.NewServeMux()
	if err := transport.RegisterPreview(mux, directory, nil, 100, true); err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items []struct {
			Providers   []contract.Ref `json:"providers"`
			Unavailable bool
			Disabled    []contract.Ref `json:"disabled_providers"`
		} `json:"items"`
	}
	replayCall(t, mux, "capabilities", "", nil, 200, &page)
	if len(page.Items) != 1 || page.Items[0].Unavailable || len(page.Items[0].Providers) != 2 || page.Items[0].Providers[0].ID != "alternate" || len(page.Items[0].Disabled) != 1 || page.Items[0].Disabled[0].ID != "mitmdump" {
		t.Fatalf("mixed providers: %+v", page)
	}

}

func TestCatalogNoProvider(t *testing.T) {
	const path = "capabilities/http-record-v1.yaml"
	files := fstest.MapFS{}
	for _, p := range []string{path, "providers/mitmdump-v1.yaml"} {
		data, err := os.ReadFile("../../catalog/" + p)
		if err != nil {
			t.Fatal(err)
		}
		files[p] = &fstest.MapFile{Data: data}
	}
	orphan := strings.Replace(string(files[path].Data), "traffic.http.record", "traffic.http.extra", 1)
	orphan = strings.Replace(orphan, "name: ", "name: extra ", 1)
	orphan = strings.Replace(orphan, "  defaultProvider: {id: mitmdump, version: v1}", "", 1)
	files["capabilities/extra.yaml"] = &fstest.MapFile{Data: []byte(orphan)}
	directory, err := catalog.Load(files, catalog.Registry{Adapters: []string{"http-traffic-record"}, Providers: []string{"mitmdump"}, Executors: []string{"local-process"}, DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	if err := transport.RegisterPreview(mux, directory, nil, 100, true); err != nil {
		t.Fatal(err)
	}
	type item struct {
		Metadata    contract.Ref
		Providers   []contract.Ref
		Reason      string `json:"unavailable_reason"`
		Unavailable bool
	}
	var page struct{ Items []item }
	var detail item
	replayCall(t, mux, "capabilities?q=extra", "", nil, 200, &page)
	replayCall(t, mux, "capabilities/traffic.http.extra/versions/v1", "", nil, 200, &detail)
	if len(page.Items) != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	for _, v := range []item{detail, page.Items[0]} {
		if v.Metadata.ID != "traffic.http.extra" || !v.Unavailable || v.Reason != "providers_missing" || v.Providers == nil || len(v.Providers) != 0 {
			t.Fatalf("missing provider reported as available: %+v", v)
		}
	}
	_, err = planner.ResolveProvider(directory, scenario.Step{ID: "missing", Capability: detail.Metadata}, func(contract.Provider) error { t.Fatal("assessed absent tool"); return nil })
	if err == nil || !strings.Contains(err.Error(), "no registered provider") {
		t.Fatalf("no provider diagnostic: %v", err)
	}
}
