package planner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	files "github.com/DADAFSAF/yxqdlkaf-experiment-platform/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestPreviewCandidateOutput(t *testing.T) {
	const capPath = "capabilities/http-record-v1.yaml"
	const toolPath = "providers/mitmdump-v1.yaml"
	read := func(path string) string {
		data, err := files.Declarations.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	original := contract.Ref{ID: "mitmdump", Version: "v1"}
	live := contract.Ref{ID: "live", Version: "v1"}
	capRef := contract.Ref{ID: "traffic.http.record", Version: "v1"}
	for _, mode := range []string{"unique", "missing", "explicit", "default", "ambiguous", "cancel", "timeout", "cancel_during_check", "no_fallback"} {
		t.Run(mode, func(t *testing.T) {
			// Both fixture steps share a capability. Only the consumer binds
			// the capture, so declare its input without requiring it on produce.
			decl := strings.Replace(read(capPath), "  inputs: []",
				"  inputs: [{name: source, type: http-capture, version: v1, optional: true}]", 1)
			if mode != "default" {
				decl = strings.Replace(decl, "  defaultProvider: {id: mitmdump, version: v1}\n", "", 1)
			}
			dir, err := catalog.Load(fstest.MapFS{
				capPath: {Data: []byte(decl)}, toolPath: {Data: []byte(read(toolPath))},
				"providers/live.yaml": {Data: []byte(strings.Replace(read(toolPath), "id: mitmdump", "id: live", 1))},
			}, catalog.Registry{Adapters: []string{"http-traffic-record"}, Providers: []string{"mitmdump"}, Executors: []string{"local-process"}, DataTypes: []contract.Ref{{ID: "http-capture", Version: "v1"}}})
			if err != nil {
				t.Fatal(err)
			}
			producer := scenario.Step{ID: "produce", Capability: capRef}
			if mode == "explicit" {
				producer.Provider = original
			}
			if mode == "no_fallback" {
				producer.Provider = live
			}
			consumer := scenario.Step{ID: "consume", Capability: capRef, Provider: original,
				Inputs:       map[string]scenario.Source{"source": {Step: producer.ID, Output: "capture"}},
				Dependencies: []scenario.Dependency{{Step: producer.ID, Gate: scenario.WhileRunning}}}
			if mode == "ambiguous" {
				consumer.Dependencies = nil
			}
			scene := scenario.Definition{Ref: contract.Ref{ID: "scene", Version: "v1"}, ProjectID: "project", Steps: []scenario.Step{consumer, producer}}
			store := &previewStore{save: true}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			service := PreviewService{Catalog: dir, Scenarios: singleScene{scene}, Freezer: Freezer{Store: store, CurrentGeneration: func(context.Context) (string, error) { return "g1", nil }},
				ResolveCandidate: func(_ context.Context, s scenario.Step, p contract.Provider) (StepMaterial, error) {
					m := testExecution().Steps[0]
					m.Binding.Provider = p.Metadata
					result := StepMaterial{Target: m.Target, AdapterContract: m.AdapterContract, Binding: m.Binding, BudgetMS: m.BudgetMS, Intent: m.Intent}
					if s.ID == producer.ID {
						calls++
						if s.Target != "effective" || string(s.Parameters["durationSeconds"]) != "12" {
							t.Fatal("candidate did not see overrides")
						}
						if mode == "cancel_during_check" {
							cancel()
						}
						if mode == "cancel" {
							return StepMaterial{}, context.Canceled
						}
						if mode == "timeout" {
							return StepMaterial{}, context.DeadlineExceeded
						}
						if p.Metadata == live {
							result.Outputs = map[string]Output{"capture": {Availability: DuringOperation}}
						} else if mode != "missing" {
							result.Outputs = map[string]Output{"capture": {Availability: AfterExit}}
						}
					}
					return result, nil
				}, CheckExecution: func(context.Context, Execution) error {
					if mode == "no_fallback" {
						return errors.New("capacity unavailable")
					}
					return nil
				}}
			out, err := service.Preview(ctx, PreviewRequest{
				Scenario:  scene.Ref,
				Targets:   map[string]string{"produce": "effective"},
				Overrides: map[string]map[string]json.RawMessage{"produce": {"durationSeconds": json.RawMessage("12")}},
			}, 60000, nil)
			if mode == "unique" || mode == "missing" {
				frozen := store.snapshot.Execution.Steps
				if err != nil || calls != 2 || store.writes != 1 || len(out.Bindings) != 2 || len(frozen) != 2 ||
					out.Bindings[0].Binding.Basis != ExplicitProvider || frozen[0].Basis != ExplicitProvider || frozen[0].Binding.Provider != original ||
					out.Bindings[1].Binding.Basis != UniqueProvider || frozen[1].Basis != UniqueProvider || frozen[1].Binding.Provider != live {
					t.Fatalf("unique candidate not frozen: calls=%d writes=%d err=%v", calls, store.writes, err)
				}
				return
			}
			if err == nil || store.writes != 0 || out.ID != "" {
				t.Fatalf("unexpected preview: writes=%d err=%v", store.writes, err)
			}
			switch mode {
			case "cancel", "timeout", "cancel_during_check":
				want := context.Canceled
				if mode == "timeout" {
					want = context.DeadlineExceeded
				}
				if calls != 1 || !errors.Is(err, want) {
					t.Fatalf("interruption became candidate rejection: %v calls=%d", err, calls)
				}
			case "ambiguous":
				if !strings.Contains(err.Error(), "specify one") {
					t.Fatal(err)
				}
			case "no_fallback":
				if calls != 1 || !strings.Contains(err.Error(), "capacity unavailable") {
					t.Fatal(err)
				}
			default:
				var relation *RelationshipError
				if calls != 1 || !errors.As(err, &relation) || relation.Step != "produce" || !strings.Contains(relation.Detail, "capture") || !strings.Contains(relation.Detail, "while_running") {
					t.Fatalf("wrong diagnostic: %v", err)
				}
			}
		})
	}
}
