package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestLinuxGeneratorPartialScope(t *testing.T) {
	python, home, packages, group := os.Getenv("PG_V3_TEST_COMPARISON_PYTHON"), os.Getenv("PG_V3_TEST_COMPARISON_HOME"), os.Getenv("PG_V3_TEST_COMPARISON_PACKAGES"), os.Getenv("PG_V3_TEST_CGROUP")
	if python == "" || home == "" || packages == "" || group == "" {
		t.Skip("requires deployed Python, DuckDB, and delegated cgroup")
	}
	binary, err := os.ReadFile(python)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(binary))
	script := []byte(`import json
import sys
wanted, key, result, manifest = sys.argv[1:]
with open(result, "x", encoding="utf8") as out:
    for n in range(1, 8):
        out.write(json.dumps({key: str(n)}) + "\n")
with open(manifest, "x", encoding="utf8") as out:
    json.dump({"reported_rows": int(wanted)}, out)
`)
	scriptDigest := fmt.Sprintf("%x", sha256.Sum256(script))
	scriptPath := filepath.Join(t.TempDir(), "generate.py")
	if err := os.WriteFile(scriptPath, script, 0600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", digest)
	settings.PreviewBindingsPath = replayConfig(t, config.PreviewSettings{
		Location: config.Registration{Authority: "infra", ID: "local", Revision: "r1"},
		Comparison: &config.ComparisonSettings{ToolSHA256: digest, Targets: []config.ComparisonTarget{
			{Registration: config.Registration{Authority: "infra", ID: "workspace", Revision: "r1"}, ProjectID: "shop", GeneratorSHA256: scriptDigest},
		}, Execution: &config.ComparisonExecutionSettings{Python: python, PythonHome: home, PackageDirectory: packages, Workspace: workspace, CgroupRoot: group,
			Generators: map[string]string{scriptDigest: scriptPath}}},
	})
	handler, db := replayService(t, settings)
	var actual struct{ Ref contract.Ref }
	var rows strings.Builder
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&rows, "{\"id\":\"%d\"}\n", n)
	}
	replayCall(t, handler, "comparison-datasets?project_id=shop", "actual-seven", []byte(rows.String()), 201, &actual)
	parent := t
	for _, tc := range []struct {
		name, gate string
		minimum    int
		keys       []string
		want       int
	}{
		{"fixed", "after_terminal", 0, nil, 0},
		{"allowed", "after_terminal", 7, []string{"7"}, 1},
		{"project_files", "after_terminal", 7, []string{"7"}, 1},
		{"both_generated_imported", "after_terminal", 7, []string{"7"}, 1},
		{"both_generated", "after_terminal", 7, []string{"7"}, 1},
		{"both_generated_blocked", "after_terminal", 7, []string{"7"}, 0},
		{"too_few", "after_terminal", 8, nil, 0},
		{"missing_key", "after_terminal", 7, []string{"8"}, 0},
		{"requires_success", "after_success", 0, nil, 0},
		{"restart_generate", "after_terminal", 7, nil, 0},
		{"restart_diff", "after_terminal", 7, nil, 1},
		{"restart_before_generate", "after_terminal", 7, nil, 0},
		{"restart_before_diff", "after_terminal", 7, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			generate := map[string]any{"id": "generate", "capability": capability.GeneratorRef, "target": "workspace", "parameters": map[string]any{"rows": 10, "keyField": "id"}}
			var original, template struct{ Ref contract.Ref }
			if tc.name == "project_files" {
				var changed, wrong, foreign struct{ Ref contract.Ref }
				replayCall(t, handler, "project-scripts?project_id=shop", "script-original", script, 201, &original)
				replayCall(t, handler, "project-scripts?project_id=shop&file_id="+original.Ref.ID, "script-revision", append([]byte("# revision\n"), script...), 201, &changed)
				replayCall(t, handler, "project-scripts?project_id=other", "other-script", script, 201, &foreign)
				replayCall(t, handler, "parameter-templates?project_id=shop", "template-original", []byte(`{"rows":10,"keyField":"id"}`), 201, &template)
				replayCall(t, handler, "parameter-templates?project_id=shop&file_id="+template.Ref.ID, "template-revision", []byte(`{"rows":8,"keyField":"id"}`), 201, &wrong)
				for _, pair := range [][2]contract.Ref{{changed.Ref, template.Ref}, {foreign.Ref, template.Ref}, {original.Ref, wrong.Ref}, {template.Ref, original.Ref}, {original.Ref, template.Ref}} {
					generate["inputs"] = map[string]any{"script": map[string]any{"artifact": pair[0]}, "template": map[string]any{"artifact": pair[1]}}
					if pair[0] == original.Ref && pair[1] == template.Ref {
						break
					}
					var invalid scenario.Version
					replayCall(t, handler, "scenarios", "", map[string]any{"project_id": "shop", "name": "invalid binding", "steps": []any{generate}}, 201, &invalid)
					replayCall(t, handler, "plans", "", map[string]string{"scenario_id": invalid.Definition.Ref.ID, "scenario_version": invalid.Definition.Ref.Version}, 422, nil)
				}
			}
			source := map[string]any{"step": "generate", "output": "dataset"}
			if tc.minimum > 0 {
				source["coverage"] = contract.DatasetRequirement{MinRows: tc.minimum, RequiredKeys: tc.keys}
			}
			compare := map[string]any{"id": "diff", "capability": capability.ComparisonRef, "target": "workspace",
				"parameters":   map[string]any{"mapping": map[string]any{"keys": []any{map[string]string{"left": "id", "right": "id", "type": "string"}}}},
				"inputs":       map[string]any{"left": source, "right": map[string]any{"artifact": actual.Ref}},
				"dependencies": []any{map[string]string{"step": "generate", "gate": tc.gate}},
			}
			steps := []any{generate, compare}
			wantSources := 1
			if strings.HasPrefix(tc.name, "both_generated") {
				secondMinimum := tc.minimum
				if tc.name == "both_generated_blocked" {
					secondMinimum++
				}
				wantSources = 2
				other := map[string]any{"id": "second", "capability": capability.GeneratorRef, "target": "workspace", "parameters": generate["parameters"]}
				compare["inputs"].(map[string]any)["right"] = map[string]any{"step": "second", "output": "dataset", "coverage": contract.DatasetRequirement{MinRows: secondMinimum, RequiredKeys: tc.keys}}
				compare["dependencies"] = append(compare["dependencies"].([]any), map[string]string{"step": "second", "gate": tc.gate})
				steps = []any{generate, other, compare}
			}
			var scene struct{ Configuration struct{ Ref contract.Ref } }
			replayCall(t, handler, "scenarios", "", map[string]any{"project_id": "shop", "name": tc.name, "steps": steps}, 201, &scene)
			left, right, diff := "generate", "second", "diff"
			if tc.name == "both_generated_imported" {
				var imported struct{ Steps []scenario.Step }
				replayCall(t, handler, "scenarios/import-steps", "", map[string]any{"source": scene.Configuration.Ref}, 200, &imported)
				if len(imported.Steps) != 3 {
					t.Fatal("missing imported steps")
				}
				left, right, diff = imported.Steps[0].ID, imported.Steps[1].ID, imported.Steps[2].ID
				if left == "generate" || right == "second" || diff == "diff" || imported.Steps[2].Inputs["left"].Step != left || imported.Steps[2].Inputs["right"].Step != right {
					t.Fatal("import lost bindings")
				}
				var saved scenario.Version
				replayCall(t, handler, "scenarios", "", map[string]any{"project_id": "shop", "name": "expanded", "steps": imported.Steps}, 201, &saved)
				if saved.Definition.Steps[2].Origin == nil || saved.Definition.Steps[2].Origin.Source != scene.Configuration.Ref {
					t.Fatal("missing provenance")
				}
				scene.Configuration.Ref = saved.Definition.Ref
			}
			var plan planner.PlanRef
			replayCall(t, handler, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
			if tc.name == "both_generated_imported" {
				var other planner.PlanRef
				replayCall(t, handler, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &other)
				if plan.ID == other.ID || plan.Digest != other.Digest {
					t.Fatal("repeated preview changed imported steps")
				}
			}
			var run struct {
				ID string `json:"run_id"`
			}
			step, restart := strings.CutPrefix(tc.name, "restart_")
			step, before := strings.CutPrefix(step, "before_")
			table, condition := "run_events", "NEW.kind='step_finished' AND NEW.step_key="
			if before {
				table, condition = "artifacts", "NEW.producer_step="
			}
			if restart {
				_, err := db.ExecContext(t.Context(), `CREATE SEQUENCE interrupt_commit;
 CREATE FUNCTION interrupt_step() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN PERFORM nextval('interrupt_commit'); RAISE EXCEPTION 'interrupt publication or terminal commit'; END $$;
 CREATE TRIGGER interrupt_step BEFORE INSERT ON `+table+` FOR EACH ROW
 WHEN (`+condition+`'`+step+`') EXECUTE FUNCTION interrupt_step()`)
				if err != nil {
					t.Fatal(err)
				}
			}
			replayCall(t, handler, "runs", plan.Generation+":"+tc.name, map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}, 202, &run)
			if restart {
				deadline := time.Now().Add(15 * time.Second)
				for {
					var hit bool
					if err := db.QueryRowContext(t.Context(), "SELECT is_called FROM interrupt_commit").Scan(&hit); err != nil {
						t.Fatal(err)
					}
					if hit {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("step did not reach commit")
					}
					time.Sleep(20 * time.Millisecond)
				}
				handler.(*serviceWithShutdown).Shutdown()
				if _, err := db.ExecContext(t.Context(), `DROP TRIGGER interrupt_step ON `+table+`; DROP FUNCTION interrupt_step(); DROP SEQUENCE interrupt_commit`); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				var err error
				handler, db, err = configureService(parent.Context(), settings, false)
				if err != nil {
					t.Fatal(err)
				}
				next, conn := handler.(*serviceWithShutdown), db
				parent.Cleanup(func() { next.Shutdown(); conn.Close() })
				if entries, err := os.ReadDir(workspace); err != nil || len(entries) != 0 {
					t.Fatalf("workspace not retired: %v %v", entries, err)
				}
				var outputs, attempts int
				err = db.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM attempts WHERE run_id=$1 AND step_key=$2),
 (SELECT count(*) FROM evidence e JOIN artifacts f USING(artifact_id)
 WHERE e.run_id=$1 AND e.step_key=$2 AND f.producer_run=e.run_id AND f.producer_attempt=e.attempt_id)`, run.ID, step).Scan(&attempts, &outputs)
				if err != nil || attempts != 1 || outputs != 1 {
					t.Fatalf("original operation not recovered: attempts=%d outputs=%d err=%v", attempts, outputs, err)
				}

			}
			report := awaitReplay(t, handler, run.ID)
			if tc.name == "project_files" {
				var used int
				err := db.QueryRowContext(t.Context(), `SELECT count(DISTINCT u.input_slot) FROM artifact_uses u JOIN artifacts f USING(artifact_id) JOIN attempts a ON a.run_id=u.run_id AND a.step_key=u.step_key AND a.attempt_id=u.attempt_id WHERE u.run_id=$1 AND u.step_key='generate' AND u.released_at IS NOT NULL AND ((u.input_slot='script' AND f.file_id=$2 AND f.version::text=$3) OR (u.input_slot='template' AND f.file_id=$4 AND f.version::text=$5))`, run.ID, original.Ref.ID, original.Ref.Version, template.Ref.ID, template.Ref.Version).Scan(&used)
				if err != nil || used != 2 {
					t.Fatalf("missing exact project file uses: %d %v", used, err)
				}
			}
			if len(report.Generation) != wantSources || report.Generation[0].Requested != 10 || report.Generation[0].Reported != 10 || report.Generation[0].Verified != 7 {
				t.Fatalf("missing generation coverage in report: %+v", report.Generation)
			}
			for _, source := range report.Generation {
				if source.Requested != 10 || source.Reported != 10 || source.Verified != 7 {
					t.Fatalf("incorrect per-step coverage: %+v", source)
				}
			}
			if (report.DataComparison != nil) != (tc.want == 1) || tc.want == 1 && report.DataComparison.FieldCompared != 7 {
				t.Fatalf("unexpected comparison on partial sample: %+v", report)
			}
			if tc.name == "both_generated_imported" {
				var matched int
				err := db.QueryRowContext(t.Context(), `SELECT count(DISTINCT s.step_key)
 FROM runs r JOIN plans p USING(plan_id)
 JOIN step_runs s USING(run_id)
 JOIN attempts a ON a.run_id=s.run_id AND a.step_key=s.step_key
 JOIN run_events c ON c.run_id=s.run_id AND c.step_key=s.step_key AND c.attempt_id=a.attempt_id AND c.kind='execution_call_recorded'
 JOIN run_events e ON e.run_id=s.run_id AND e.step_key=s.step_key AND e.attempt_id=a.attempt_id AND e.kind='execution_receipt_recorded'
 WHERE r.run_id=$1 AND p.plan_id=$2 AND s.step_key IN ($3,$4,$5)
 AND p.snapshot->'steps'->(s.ordinal-1)->>'id'=s.step_key
 AND c.payload#>>'{call,step_key}'=s.step_key AND c.payload#>>'{call,action}'='start'
 AND c.payload#>>'{call,operation_id}'=a.operation_id AND c.payload->'call'=e.payload#>'{fact,call}' AND e.seq>c.seq`, run.ID, plan.ID, left, right, diff).Scan(&matched)
				if err != nil || matched != 3 {
					t.Fatalf("step identity across plan, attempt, request and receipt: matched=%d err=%v", matched, err)
				}
			}
			var starts, reported, verified int
			err := db.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM attempts WHERE run_id=$1 AND step_key=$2),
 (SELECT payload#>>'{result,dataset_coverage,reported}' FROM run_events WHERE run_id=$1 AND step_key=$3 AND kind='step_finished'),
 (SELECT payload#>>'{result,dataset_coverage,verified}' FROM run_events WHERE run_id=$1 AND step_key=$3 AND kind='step_finished')`, run.ID, diff, left).Scan(&starts, &reported, &verified)
			if err != nil || starts != tc.want || reported != 10 || verified != 7 {
				t.Fatalf("starts=%d reported=%d verified=%d err=%v", starts, reported, verified, err)
			}
			if tc.want == 1 {
				if wantSources == 2 {
					var linked int
					err := db.QueryRowContext(t.Context(), `SELECT count(DISTINCT u.input_slot) FROM artifact_uses u
 JOIN artifacts f ON f.artifact_id=u.artifact_id
 JOIN attempts a ON a.run_id=f.producer_run AND a.step_key=f.producer_step AND a.attempt_id=f.producer_attempt
 WHERE u.run_id=$1 AND u.step_key=$2 AND f.producer_run=u.run_id
 AND ((u.input_slot='left' AND f.producer_step=$3) OR (u.input_slot='right' AND f.producer_step=$4))`, run.ID, diff, left, right).Scan(&linked)
					if err != nil || linked != 2 {
						t.Fatalf("wrong producer links %d %v", linked, err)
					}
				}
				var inOrder int
				err := db.QueryRowContext(t.Context(), `SELECT count(DISTINCT producer.step_key) FROM run_events producer JOIN run_events consumer ON consumer.run_id=producer.run_id
 WHERE producer.run_id=$1 AND producer.step_key IN ($3,$4) AND producer.kind='step_finished'
 AND consumer.step_key=$2 AND consumer.kind='start_intent_recorded' AND consumer.seq>producer.seq`, run.ID, diff, left, right).Scan(&inOrder)
				if err != nil || inOrder != wantSources {
					t.Fatalf("consumer started before original terminal commit: %v", err)
				}
			}

		})
	}
}
