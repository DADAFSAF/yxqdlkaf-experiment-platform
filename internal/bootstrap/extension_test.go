package bootstrap

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

type extensionScene struct{ scene scenario.Definition }

func (r extensionScene) Find(context.Context, scenario.Ref) (scenario.Definition, error) {
	return r.scene, nil
}

type extensionStore struct{ plan planner.Snapshot }

func (s *extensionStore) Create(_ context.Context, p planner.Snapshot) error     { s.plan = p; return nil }
func (s *extensionStore) Find(context.Context, string) (planner.Snapshot, error) { return s.plan, nil }

func TestDeclarationExtension(t *testing.T) {
	files := fstest.MapFS{}
	for _, path := range []string{"capabilities/http-record-v1.yaml", "providers/mitmdump-v1.yaml", "capabilities/http-replay-v1.yaml", "providers/mitmdump-replay-v1.yaml"} {
		data, err := os.ReadFile("../../catalog/" + path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = &fstest.MapFile{Data: data}
		alias := strings.ReplaceAll(string(data), "traffic.http.record", "quality.trace")
		alias = strings.ReplaceAll(alias, "id: mitmdump,", "id: secondary,")
		suffix := "/extra.yaml"
		if strings.Contains(path, "replay") {
			suffix = "/play.yaml"
			alias = strings.ReplaceAll(alias, "traffic.http.replay", "quality.play")
			alias = strings.ReplaceAll(alias, "id: mitmdump-replay,", "id: playback,")
		}
		files[strings.Split(path, "/")[0]+suffix] = &fstest.MapFile{Data: []byte(alias)}
	}
	load := func() *catalog.Catalog {
		dir, err := catalog.Load(files, executionRegistry())
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	dir := load()
	if _, err := ExecutionPolicies(dir); err != nil {
		t.Fatal(err)
	}
	reg := config.Registration{ID: "fixture", Authority: "fixture", Revision: "1"}
	settings := config.PreviewSettings{Location: reg, RecordingToolSHA256: strings.Repeat("a", 64), Targets: []config.HTTPTarget{{Registration: reg, ProjectID: "shop", URL: "https://fixture.invalid"}}}
	ref := contract.Ref{ID: "quality.trace", Version: "v1"}
	sc := scenario.Definition{Ref: contract.Ref{ID: "sample", Version: "v1"}, ProjectID: "shop", Steps: []scenario.Step{{ID: "record", Capability: ref, Target: "fixture"}}}
	sc.Steps = append(sc.Steps, scenario.Step{ID: "play", Target: "fixture", Capability: contract.Ref{ID: "quality.play", Version: "v1"}, Dependencies: []scenario.Dependency{{Step: "record", Gate: scenario.AfterSuccess}}, Inputs: map[string]scenario.Source{"sample": {Step: "record", Output: "capture"}}})
	store := &extensionStore{}
	service, err := RecordingPreview(dir, extensionScene{sc}, planner.Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) { return "g1", nil }}, settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := planner.PreviewRequest{Scenario: sc.Ref, Overrides: map[string]map[string]json.RawMessage{"record": {"durationSeconds": json.RawMessage("12")}}}
	if _, err = service.Preview(t.Context(), req, 900000, nil); err != nil {
		t.Fatal(err)
	}
	step := store.plan.Execution.Steps[0]
	if step.Capability != ref || step.AdapterContract.ID != "http-traffic-record" || step.Binding.Provider.ID != "secondary" || string(step.Parameters["durationSeconds"].Value) != "12" {
		t.Fatal("lost frozen identity or override")
	}
	if err := ValidateTrafficPlan(t.Context(), dir, settings, nil, store.plan); err != nil {
		t.Fatal(err)
	}
	keys, err := RecordingBindings(dir, settings)
	if err != nil {
		t.Fatal(err)
	}
	matches := 0
	for _, key := range keys {
		if key.Digest == step.Binding.ContractDigest && key.Provider == step.Binding.ProviderImplementation && key.Executor == step.Binding.ExecutorImplementation {
			matches++
		}
	}
	if matches != 1 || len(keys) != 2 {
		t.Fatal("expected distinct dispatch keys", keys)
	}
	play := store.plan.Execution.Steps[1]
	if play.Capability.ID != "quality.play" || play.Binding.Provider.ID != "playback" || play.Inputs["sample"].Step != "record" {
		t.Fatal("lost replay identity or source")
	}
	replayKeys, err := ReplayBindings(dir, settings)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, key := range replayKeys {
		if key.Digest == play.Binding.ContractDigest && key.Provider == play.Binding.ProviderImplementation && key.Executor == play.Binding.ExecutorImplementation {
			found = true
		}
	}
	if !found {
		t.Fatal("missing replay dispatch binding")
	}
	extra := files["capabilities/extra.yaml"]
	extra.Data = []byte(strings.Replace(string(extra.Data), "unit: s", "unit: ms", 1))
	if _, err := ExecutionPolicies(load()); err == nil {
		t.Fatal("incompatible adapter contract accepted")
	}
}

func TestProductionRegistryRejectsRetiredCatalog(t *testing.T) {
	root := os.DirFS("../../tests/testdata/retired")
	for _, sub := range []string{"capabilities", "providers"} {
		entries, err := fs.ReadDir(root, sub)
		if err != nil || len(entries) == 0 {
			t.Fatal("missing retired declarations", err)
		}
	}
	if _, err := catalog.Load(root, executionRegistry()); err == nil {
		t.Fatal("retired implementations registered")
	}
}

func TestPreviewAdapterRegistration(t *testing.T) {
	dir, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	d := recordingDeployment{directory: dir}
	for ref, a := range previewAdapters {
		if _, exists := dir.Capability(ref); !exists || !a.complete() {
			t.Fatalf("missing declaration or strategy for %v", ref)
		}
		bad := a
		bad.check = nil
		if bad.complete() {
			t.Fatalf("missing scope check accepted for %v", ref)
		}
		if !a.previewOnly {
			bad = a
			bad.admit = nil
			bad.matches = nil
			if bad.complete() {
				t.Fatalf("missing start checks silently became preview-only for %v", ref)
			}
		}
		ref.Version = "unregistered"
		if _, ok := d.adapterFor(ref); ok {
			t.Fatalf("unexpected version fallback for %v", ref)
		}
		if _, err := d.resolve(t.Context(), scenario.Step{Capability: ref}, contract.Provider{}); err == nil {
			t.Fatal("unknown version was materialized")
		}
	}
}

type chainCapture struct{ ref contract.Ref }

func (c chainCapture) HasReplaySample(_ context.Context, ref contract.Ref, project string, maxBytes int64) (bool, error) {
	return ref == c.ref && project == "project" && maxBytes > 0, nil
}

func TestSampleChainReplayDeclaration(t *testing.T) {
	files := fstest.MapFS{}
	for _, name := range []string{"capabilities/http-replay-v1.yaml", "providers/mitmdump-replay-v1.yaml",
		"capabilities/data-generator-v1.yaml", "providers/project-jsonl-generator-v1.yaml",
		"capabilities/data-compare-v1.yaml", "providers/duckdb-comparison-v1.yaml"} {
		b, err := os.ReadFile("../../catalog/" + name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: b}
	}
	alias := contract.Ref{ID: "quality.play", Version: "v1"}
	capFile := "capabilities/http-replay-v1.yaml"
	toolFile := "providers/mitmdump-replay-v1.yaml"
	files["capabilities/play.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(string(files[capFile].Data), replayRef.ID, alias.ID, 1))}
	files[toolFile].Data = []byte(strings.Replace(string(files[toolFile].Data), "  operations:", "    - {capability: quality.play, version: v1}\n  operations:", 1))
	dir, err := catalog.Load(files, executionRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ExecutionPolicies(dir); err != nil {
		t.Fatal(err)
	}
	reg := config.Registration{ID: "fixture", Authority: "fixture", Revision: "1"}
	digest := strings.Repeat("a", 64)
	settings := config.PreviewSettings{Location: reg, RecordingToolSHA256: digest,
		Targets: []config.HTTPTarget{{Registration: reg, ProjectID: "project", URL: "https://fixture.invalid"}},
		Comparison: &config.ComparisonSettings{ToolSHA256: digest, Execution: &config.ComparisonExecutionSettings{},
			Targets: []config.ComparisonTarget{{Registration: reg, ProjectID: "project", GeneratorSHA256: digest}}}}
	capture := chainCapture{contract.Ref{ID: "capture", Version: "v1"}}
	source := scenario.Source{Step: "generate", Output: "dataset", Coverage: &contract.DatasetRequirement{MinRows: 7}}
	after := []scenario.Dependency{{Step: "generate", Gate: scenario.AfterTerminal}}
	generate := map[string]json.RawMessage{"rows": []byte("10"), "keyField": []byte(`"id"`)}
	for _, ref := range []contract.Ref{replayRef, alias} {
		t.Run(ref.ID, func(t *testing.T) {
			scene := scenario.Definition{Ref: contract.Ref{ID: "sample", Version: "v1"}, ProjectID: "project", Steps: []scenario.Step{
				{ID: "generate", Capability: capability.GeneratorRef, Target: reg.ID, Parameters: generate},
				{ID: "play", Capability: ref, Target: reg.ID, Dependencies: after, Inputs: map[string]scenario.Source{"scope": source, "sample": {Artifact: &capture.ref}}, Parameters: map[string]json.RawMessage{"maxEntries": []byte("1")}},
				{ID: "query", Capability: capability.GeneratorRef, Target: reg.ID, Parameters: generate, Dependencies: []scenario.Dependency{{Step: "play", Gate: scenario.AfterSuccess}}},
				{ID: "diff", Capability: capability.ComparisonRef, Target: reg.ID, Dependencies: after, Inputs: map[string]scenario.Source{"left": source, "right": {Step: "query", Output: "dataset"}}, Parameters: map[string]json.RawMessage{"mapping": []byte(`{"keys":[{"left":"id","right":"id","type":"string"}]}`)}},
			}}
			store := &extensionStore{}
			service, err := RecordingPreview(dir, extensionScene{scene}, planner.Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) { return "g1", nil }}, settings, capture)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := service.Preview(t.Context(), planner.PreviewRequest{Scenario: scene.Ref}, 900000, nil); err != nil {
				t.Fatal(err)
			}
			if err := ValidateTrafficPlan(t.Context(), dir, settings, capture, store.plan); err != nil {
				t.Fatal(err)
			}
			play := &store.plan.Execution.Steps[1]
			if play.Capability != ref || play.Inputs["scope"].Step != "generate" || play.Inputs["sample"].Artifact == nil || *play.Inputs["sample"].Artifact != capture.ref {
				t.Fatalf("changed frozen replay: %+v", play)
			}
			if ref == alias {
				t.Run("restart", func(t *testing.T) {
					policies, err := ExecutionPolicies(dir)
					if err != nil {
						t.Fatal(err)
					}
					for _, recorded := range []bool{false, true} {
						a := contract.RecoveryAttempt{OperationType: "start", RunID: "run", StepKey: play.ID, AttemptID: "attempt", OperationID: "original", StartRecorded: recorded,
							Provider: play.Binding.ProviderImplementation, Executor: play.Binding.ExecutorImplementation, BindingDigest: play.Binding.ContractDigest}
						journal := &chainRecovery{}
						recovery := runtime.TrafficRecovery{Policies: policies, Plans: store, Store: journal}
						err := recovery.Sweep(t.Context(), []contract.RecoveryRun{{Status: "running", RunID: a.RunID, PlanID: store.plan.ID, Attempts: []contract.RecoveryAttempt{a}, TerminalIncomplete: true}})
						if recorded {
							if err == nil || journal.closed || journal.completion.AttemptID != "" {
								t.Fatalf("unconfirmed replay was released: %+v %v", journal, err)
							}
						} else if err != nil || !journal.closed || !journal.hasReplay || journal.completion.AttemptID != a.AttemptID || journal.completion.FailureCode != "recovery_not_dispatched" {
							t.Fatalf("lost frozen replay identity: %+v %v", journal, err)
						}
					}
				})
				// A declaration with the same adapter but a different timeout unit
				// must not inherit a previously frozen scoped replay.
				extra := files["capabilities/play.yaml"]
				extra.Data = []byte(strings.Replace(string(extra.Data), "unit: s", "unit: ms", 1))
				changed, err := catalog.Load(files, executionRegistry())
				if err != nil {
					t.Fatal(err)
				}
				if AllowsExecution(changed, settings, store.plan.Execution) {
					t.Fatal("incompatible replay contract passed admission")
				}
			}
			play.Capability.Version = "v2"
			if AllowsExecution(dir, settings, store.plan.Execution) {
				t.Fatal("unregistered replay version passed admission")
			}
		})
	}
}

type chainRecovery struct {
	closed, hasReplay bool
	completion        persistence.TrafficCompletion
}

func (*chainRecovery) UnfinishedTrafficSteps(context.Context, string) (map[string]bool, error) {
	return map[string]bool{"play": true}, nil
}
func (s *chainRecovery) CompleteTrafficStep(_ context.Context, c persistence.TrafficCompletion) error {
	s.completion = c
	return nil
}
func (s *chainRecovery) CompleteTrafficRun(_ context.Context, _ string, hasReplay bool, _ time.Time) error {
	s.closed, s.hasReplay = true, hasReplay
	return nil
}
