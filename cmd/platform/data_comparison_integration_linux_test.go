package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestLinuxComparisonRun(t *testing.T) {
	python, home, packages, group := os.Getenv("PG_V3_TEST_COMPARISON_PYTHON"), os.Getenv("PG_V3_TEST_COMPARISON_HOME"), os.Getenv("PG_V3_TEST_COMPARISON_PACKAGES"), os.Getenv("PG_V3_TEST_CGROUP")
	if python == "" || home == "" || packages == "" || group == "" {
		t.Skip("requires deployed Python, DuckDB, and delegated cgroup")
	}
	raw, err := os.ReadFile(python)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", digest)
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	deployment := config.PreviewSettings{
		Location: config.Registration{Authority: "infra", ID: "local", Revision: "r1"},
		Comparison: &config.ComparisonSettings{ToolSHA256: digest, Targets: []config.ComparisonTarget{
			{Registration: config.Registration{Authority: "infra", ID: "workspace", Revision: "r1"}, ProjectID: "shop"},
		}, Execution: &config.ComparisonExecutionSettings{Python: python, PythonHome: home, PackageDirectory: packages, Workspace: workspace, CgroupRoot: group}},
	}
	settings.PreviewBindingsPath = replayConfig(t, deployment)
	handler, db := replayService(t, settings)
	const path = "comparison-datasets?project_id=shop"
	var first, second, sameUpload struct {
		Ref  contract.Ref
		Kind contract.Ref
	}
	dataset := []byte("{\"id\":\"001\"}\n{\"id\":\"002\"}\n")
	replayCall(t, handler, path, "expected", dataset, 201, &first)
	replayCall(t, handler, path, "expected", dataset, 201, &sameUpload)
	if first.Ref != sameUpload.Ref || first.Kind != capability.ComparisonInputRef {
		t.Fatalf("upload replay changed the published version: %+v %+v", first, sameUpload)
	}
	replayCall(t, handler, path, "expected", []byte("{\"id\":\"other\"}"), 409, nil)
	replayCall(t, handler, path, "invalid", []byte("{\"id\":1,\"id\":2}"), 422, nil)
	replayCall(t, handler, "comparison-datasets?project_id=elsewhere&file_id="+first.Ref.ID, "foreign", dataset, 404, nil)
	replayCall(t, handler, path, "actual", []byte("{\"id\":\"001\"}\n{\"id\":\"001\"}\n"), 201, &second)
	for project, count := range map[string]int{"shop": 2, "elsewhere": 0} {
		var list struct{ Items []json.RawMessage }
		replayCall(t, handler, "comparison-datasets?project_id="+project+"&offset=0", "", nil, 200, &list)
		if len(list.Items) != count {
			t.Fatalf("unexpected visible datasets for %s: %d", project, len(list.Items))
		}
	}
	left, right := first.Ref, second.Ref
	step := map[string]any{"id": "diff", "capability": capability.ComparisonRef, "target": "workspace",
		"parameters": map[string]any{"mapping": map[string]any{"keys": []any{map[string]string{"left": "id", "right": "id", "type": "string"}}}},
		"inputs":     map[string]any{"left": map[string]any{"artifact": left}, "right": map[string]any{"artifact": right}}}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, handler, "scenarios", "", map[string]any{"project_id": "shop", "name": "compare", "steps": []any{step}}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, handler, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	request := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	var run, again struct {
		ID string `json:"run_id"`
	}
	replayCall(t, handler, "runs", plan.Generation+":compare", request, 202, &run)
	report := awaitReplay(t, handler, run.ID)
	replayCall(t, handler, "runs", plan.Generation+":compare", request, 202, &again)
	verdicts := map[string]string{}
	for _, d := range report.Dimensions {
		verdicts[d.Name] = d.Status
	}
	if run.ID != again.ID || report.RunStatus != "completed" || report.DataComparison == nil || report.DataComparison.Missing != 1 || report.DataComparison.RightDuplicates != 1 ||
		verdicts["effect"] != "failed" || verdicts["business"] != "unverified" || len(report.Evidence) != 1 || report.Evidence[0].Status != "verified" {
		t.Fatalf("unexpected comparison report %+v", report)
	}
	t.Run("initial_file_version", func(t *testing.T) {
		var id, version, step string
		err := db.QueryRowContext(t.Context(), `SELECT COALESCE(fixed_inputs#>>'{evidence_snapshot,0,file,id}',''),COALESCE(fixed_inputs#>>'{evidence_snapshot,0,file,version}',''),COALESCE(fixed_inputs#>>'{evidence_snapshot,0,step_key}','') FROM evaluations WHERE run_id=$1 AND initial`, run.ID).Scan(&id, &version, &step)
		if err != nil || id != report.Evidence[0].File.ID || version != report.Evidence[0].File.Version || step != "diff" {
			t.Fatalf("terminal evidence not frozen: %s %s %s %v", id, version, step, err)
		}
	})
	t.Run("evidence_output", func(t *testing.T) {
		id := report.Evidence[0].ID
		var source string
		if err := db.QueryRowContext(t.Context(), `SELECT source_ref::text FROM evidence WHERE evidence_id=$1`, id).Scan(&source); err != nil {
			t.Fatal(err)
		}
		update := func(value string) {
			t.Helper()
			if _, err := db.ExecContext(t.Context(), `UPDATE evidence SET source_ref=$2::jsonb WHERE evidence_id=$1`, id, value); err != nil {
				t.Fatal(err)
			}
		}
		defer update(source)
		update("{}")
		replayCall(t, handler, "runs/"+run.ID+"/evidence/"+id, "", nil, 404, nil)
	})
	t.Run("report_file_version", func(t *testing.T) {
		item := report.Evidence[0]
		update := func(version string) {
			t.Helper()
			if _, err := db.ExecContext(t.Context(), `UPDATE artifacts SET version=$2 WHERE file_id=$1`, item.File.ID, version); err != nil {
				t.Fatal(err)
			}
		}
		defer update(item.File.Version)
		update("999")
		base := "runs/" + run.ID
		scoped := "?report_id=" + run.ID + "-report&report_version=v1"
		for _, suffix := range []string{"", "/content"} {
			t.Run("read"+suffix, func(t *testing.T) {
				replayCall(t, handler, base+"/evidence/"+item.ID+suffix+scoped, "", nil, 404, nil)
			})
		}
		var job struct {
			ID string `json:"evaluation_id"`
		}
		replayCall(t, handler, base+"/reevaluate", "changed-version", map[string]string{"rule_version": "data-comparison-v1"}, 202, &job)
		var status string
		if err := db.QueryRowContext(t.Context(), `SELECT fixed_inputs#>>'{evidence_snapshot,0,status}' FROM evaluations WHERE evaluation_id=$1`, job.ID).Scan(&status); err != nil || status != "missing" {
			t.Fatalf("wrong file selected for reassessment: %q, %v", status, err)
		}
		replayCall(t, handler, base+"/report?version=v1", "", nil, 200, nil)
		update(item.File.Version)
		checkVersion := func(version, want string, httpStatus int) {
			t.Helper()
			for until := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				var published bool
				err := db.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT 1 FROM reports WHERE run_id=$1 AND version=$2)`, run.ID, version).Scan(&published)
				if err != nil || time.Now().After(until) {
					t.Fatalf("waiting for %s: %v", version, err)
				}
				if published {
					break
				}
			}
			var view struct {
				Result struct {
					Evidence []struct {
						Status string
						File   contract.Ref
					}
				}
			}
			replayCall(t, handler, base+"/report?version="+version, "", nil, 200, &view)
			evidence := view.Result.Evidence
			if len(evidence) != 1 || evidence[0].Status != want || (want == "verified" && evidence[0].File != item.File) {
				t.Fatalf("%s unexpected evidence %+v", version, evidence)
			}
			replayCall(t, handler, base+"/evidence/"+item.ID+"/content?report_id="+run.ID+"-report&report_version="+version, "", nil, httpStatus, nil)
		}
		checkVersion("v1", "verified", 200)
		checkVersion("v2", "missing", 404)
		replayCall(t, handler, base+"/reevaluate", "restored-version", map[string]string{"rule_version": "data-comparison-v1"}, 202, nil)
		checkVersion("v3", "verified", 200)
		checkVersion("v2", "missing", 404)
	})
	t.Run("changed_evidence_list", func(t *testing.T) {
		base := "runs/" + run.ID
		body := map[string]string{"rule_version": "data-comparison-v1"}
		update := func(refs string) {
			t.Helper()
			if _, err := db.ExecContext(t.Context(), `UPDATE evaluations SET evidence_refs=$2::jsonb WHERE run_id=$1 AND initial`, run.ID, refs); err != nil {
				t.Fatal(err)
			}
		}
		original, err := json.Marshal([]string{report.Evidence[0].ID})
		if err != nil {
			t.Fatal(err)
		}
		defer update(string(original))
		update("[]")
		replayCall(t, handler, base+"/reevaluate", "restored-version", body, 200, nil)
		replayCall(t, handler, base+"/reevaluate", "changed-list", body, 503, nil)
		update(`["other"]`)
		replayCall(t, handler, base+"/reevaluate", "changed-list", body, 503, nil)
		var accepted bool
		if err := db.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM requests WHERE run_id=$1 AND operation='reevaluate' AND idem_key='changed-list')`, run.ID).Scan(&accepted); err != nil || accepted {
			t.Fatalf("unexpected reassessment: %v %v", accepted, err)
		}
	})
	t.Run("evidence_owner", func(t *testing.T) {
		id := report.Evidence[0].ID
		base := "runs/" + run.ID + "/evidence/" + id
		scoped := "?report_id=" + run.ID + "-report&report_version=v1"
		replace := func(file contract.Ref) {
			t.Helper()
			res, err := db.ExecContext(t.Context(), `UPDATE evidence SET artifact_id=(SELECT artifact_id FROM artifacts WHERE file_id=$1 AND version=$2)
                WHERE run_id=$3 AND evidence_id=$4`, file.ID, file.Version, run.ID, id)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				t.Fatalf("fixture update: %d %v", n, err)
			}
		}
		replayCall(t, handler, base+scoped, "", nil, 200, nil)
		replace(left)
		defer replace(report.Evidence[0].File)
		for _, path := range []string{base, base + "/content", base + scoped, base + "/content" + scoped} {
			replayCall(t, handler, path, "", nil, 404, nil)
		}
		replayCall(t, handler, "runs/"+run.ID+"/report", "", nil, 200, nil)
	})
	var attempts, released int
	err = db.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM attempts WHERE run_id=$1),
 (SELECT count(*) FROM artifact_uses u JOIN artifacts a USING(artifact_id) WHERE u.run_id=$1 AND u.released_at IS NOT NULL
 AND (u.input_slot='left' AND a.file_id=$2 OR u.input_slot='right' AND a.file_id=$3))`, run.ID, left.ID, right.ID).Scan(&attempts, &released)
	if err != nil || attempts != 1 || released != 2 {
		t.Fatalf("unexpected custody: attempts=%d released=%d err=%v", attempts, released, err)
	}
	t.Run("report_retention", func(t *testing.T) {
		testReportRetention(t, handler.(*serviceWithShutdown), db, settings.ArtifactRoot, plan)
	})
	handler.(*serviceWithShutdown).Shutdown()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	deployment.Comparison.Execution.PackageDirectory = t.TempDir() + "/missing"
	settings.PreviewBindingsPath = replayConfig(t, deployment)
	degraded, conn, err := configureService(t.Context(), settings, false)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer degraded.(*serviceWithShutdown).Shutdown()
	var item struct {
		Unavailable bool `json:"unavailable"`
	}
	replayCall(t, degraded, "capabilities/data.compare/versions/v1", "", nil, 200, &item)
	if !item.Unavailable {
		t.Fatal("missing tool still advertised as usable")
	}
	if old := awaitReplay(t, degraded, run.ID); old.DataComparison == nil || old.DataComparison.Missing != 1 {
		t.Fatal("historical comparison unavailable")
	}
	replayCall(t, degraded, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 422, nil)

}
