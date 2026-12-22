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
			source := map[string]any{"step": "generate", "output": "dataset"}
			if tc.minimum > 0 {
				source["coverage"] = contract.DatasetRequirement{MinRows: tc.minimum, RequiredKeys: tc.keys}
			}
			compare := map[string]any{"id": "diff", "capability": capability.ComparisonRef, "target": "workspace",
				"parameters":   map[string]any{"mapping": map[string]any{"keys": []any{map[string]string{"left": "id", "right": "id", "type": "string"}}}},
				"inputs":       map[string]any{"left": source, "right": map[string]any{"artifact": actual.Ref}},
				"dependencies": []any{map[string]string{"step": "generate", "gate": tc.gate}},
			}
			var scene struct{ Configuration struct{ Ref contract.Ref } }
			replayCall(t, handler, "scenarios", "", map[string]any{"project_id": "shop", "name": tc.name, "steps": []any{generate, compare}}, 201, &scene)
			var plan planner.PlanRef
			replayCall(t, handler, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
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
			if len(report.Generation) != 1 || report.Generation[0].Requested != 10 || report.Generation[0].Reported != 10 || report.Generation[0].Verified != 7 {
				t.Fatalf("missing generation coverage in report: %+v", report.Generation)
			}
			if (report.DataComparison != nil) != (tc.want == 1) || tc.want == 1 && report.DataComparison.FieldCompared != 7 {
				t.Fatalf("unexpected comparison on partial sample: %+v", report)
			}
			var starts, reported, verified int
			err := db.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM attempts WHERE run_id=$1 AND step_key='diff'),
 (SELECT payload#>>'{result,dataset_coverage,reported}' FROM run_events WHERE run_id=$1 AND step_key='generate' AND kind='step_finished'),
 (SELECT payload#>>'{result,dataset_coverage,verified}' FROM run_events WHERE run_id=$1 AND step_key='generate' AND kind='step_finished')`, run.ID).Scan(&starts, &reported, &verified)
			if err != nil || starts != tc.want || reported != 10 || verified != 7 {
				t.Fatalf("starts=%d reported=%d verified=%d err=%v", starts, reported, verified, err)
			}
			if tc.want == 1 {
				var inOrder bool
				err := db.QueryRowContext(t.Context(), `SELECT EXISTS(
 SELECT 1 FROM run_events producer JOIN run_events consumer ON consumer.run_id=producer.run_id
 WHERE producer.run_id=$1 AND producer.step_key='generate' AND producer.kind='step_finished'
 AND consumer.step_key='diff' AND consumer.kind='start_intent_recorded' AND consumer.seq>producer.seq)`, run.ID).Scan(&inOrder)
				if err != nil || !inOrder {
					t.Fatalf("consumer started before original terminal commit: %v", err)
				}
			}

		})
	}
}
