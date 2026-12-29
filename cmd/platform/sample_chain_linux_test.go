package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/provider"
)

// This fixture is the project-side converter and query client. The platform
// sees only registered read-only endpoints, versioned files and generic steps.
func TestProjectSampleChain(t *testing.T) {

	h, target, flowPython := newSampleProject(t, "")
	expected, left := generateProjectRows(t, h)
	order := replayProjectRows(t, h, flowPython, expected)
	actual := readProjectAudit(t, target, order)
	compareProjectAudit(t, h, left, actual)
}

func newSampleProject(t *testing.T, mode string) (http.Handler, *httptest.Server, string) {
	t.Helper()
	python, home, packages, group := os.Getenv("PG_V3_TEST_COMPARISON_PYTHON"), os.Getenv("PG_V3_TEST_COMPARISON_HOME"), os.Getenv("PG_V3_TEST_COMPARISON_PACKAGES"), os.Getenv("PG_V3_TEST_CGROUP")
	flowPython, tool := os.Getenv("PROVING_GROUND_FLOW_PYTHON"), os.Getenv("PG_V3_TEST_MITMDUMP")
	if python == "" || home == "" || packages == "" || group == "" || tool == "" || flowPython == "" {
		t.Skip("requires Python, DuckDB, mitmdump and delegated cgroup")
	}
	var mu sync.Mutex
	var keys []string
	var requests int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests++
		if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Cookie") != "" {
			w.WriteHeader(400)
			return
		}
		if r.URL.Path == "/audit" {
			for i, k := range keys {
				if mode == "duplicate" && k == "7" {
					k = "6"
				}
				if mode == "pending" && i == 6 {
					break
				}
				fmt.Fprintf(w, "{\"id\":%q}\n", k)
			}
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/items/")
		if len(key) != 1 || key < "1" || key > "7" {
			w.WriteHeader(404)
			return
		}
		keys = append(keys, key)
		w.WriteHeader(204)
	}))
	// Inspect actual traffic after shutdown, independently of the audit response
	// (which can deliberately omit or duplicate a result).
	if mode != "" {
		t.Cleanup(func() {
			mu.Lock()
			defer mu.Unlock()
			switch mode {
			case "matched", "duplicate", "pending":
				if requests != 8 || !slices.Equal(keys, []string{"1", "2", "3", "4", "5", "6", "7"}) {
					t.Errorf("expected seven ordered replays and one query, got %d requests, keys %v", requests, keys)
				}
			default:
				if requests != 0 {
					t.Errorf("blocked scope reached target %d times", requests)
				}
			}
		})
	}
	t.Cleanup(target.Close)
	dir := func() string {
		root := t.TempDir()
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatal(err)
		}
		return root
	}
	digest := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(b))
	}
	script := filepath.Join(dir(), "generate.py")
	if err := os.WriteFile(script, []byte(`import json,sys
wanted,key,result,manifest=sys.argv[1:]
with open(result,"x") as out:
    for n in range(7,0,-1):
        print(json.dumps({key:str(n)}),file=out)
with open(manifest,"x") as out:
    json.dump({"reported_rows":int(wanted)},out)
`), 0600); err != nil {
		t.Fatal(err)
	}
	workspace := dir()
	settings := replaySettings(t, target.URL, digest(tool))
	settings.RecordingExecutionPath = replayConfig(t, config.RecordingExecutionSettings{Executable: tool, Workspace: workspace, CgroupRoot: group, ArtifactRoot: settings.ArtifactRoot, Listen: "127.0.0.1:18089"})
	reg := func(id string) config.Registration {
		return config.Registration{Authority: "infra", ID: id, Revision: "one"}
	}
	preview := config.PreviewSettings{Location: reg("local"), RecordingToolSHA256: digest(tool),
		Comparison: &config.ComparisonSettings{ToolSHA256: digest(python), Targets: []config.ComparisonTarget{{Registration: reg("workspace"), ProjectID: "shop", GeneratorSHA256: digest(script)}},
			Execution: &config.ComparisonExecutionSettings{Python: python, PythonHome: home, PackageDirectory: packages, Workspace: workspace, CgroupRoot: group, Generators: map[string]string{digest(script): script}}}}
	preview.Targets = []config.HTTPTarget{{Registration: reg("shop"), ProjectID: "shop", URL: target.URL + "/audit"}}
	for n := 1; n <= 7; n++ {
		preview.Targets = append(preview.Targets, config.HTTPTarget{Registration: reg(fmt.Sprintf("item-%d", n)), ProjectID: "shop", URL: fmt.Sprintf("%s/items/%d", target.URL, n)})
	}
	if mode != "" {
		query := filepath.Join(dir(), "query.py")
		body := fmt.Sprintf(`import json,sys,urllib.request
wanted,key,result,manifest=sys.argv[1:]
with urllib.request.urlopen("%s/audit",timeout=3) as response:
    rows=[json.loads(line) for line in response]
with open(result,"x") as out:
    for n,row in enumerate(rows):
        row[key]=str(n)
        print(json.dumps(row),file=out)
with open(manifest,"x") as out:
    json.dump({"reported_rows":len(rows)},out)
`, target.URL)
		if err := os.WriteFile(query, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		preview.Comparison.Targets = append(preview.Comparison.Targets, config.ComparisonTarget{Registration: reg("audit"), ProjectID: "shop", GeneratorSHA256: digest(query)})
		preview.Comparison.Execution.Generators[digest(query)] = query
	}
	settings.PreviewBindingsPath = replayConfig(t, preview)
	h, _ := replayService(t, settings)

	return h, target, flowPython
}
func submitSampleSteps(t *testing.T, h http.Handler, name string, steps []any) (string, evaluation.Result) {
	t.Helper()
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": "shop", "name": name, "steps": steps}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, 201, &plan)
	var saved, again struct {
		ID string `json:"run_id"`
	}
	body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	replayCall(t, h, "runs", plan.Generation+":"+name, body, 202, &saved)
	// Serial replay starts a new process per sample. Allow the full chain to
	// publish its report without changing any step or Run deadline.
	result := awaitReplayReport(t, h, saved.ID, 90*time.Second)
	replayCall(t, h, "runs", plan.Generation+":"+name, body, 202, &again)
	if saved.ID != again.ID {
		t.Fatal("repeated delivery")
	}
	return saved.ID, result
}

func generateProjectRows(t *testing.T, h http.Handler) ([]byte, contract.Ref) {
	t.Helper()
	generate := map[string]any{"id": "generate", "capability": capability.GeneratorRef, "target": "workspace", "parameters": map[string]any{"rows": 10, "keyField": "id"}}
	source, gen := submitSampleSteps(t, h, "generate", []any{generate})
	if len(gen.Generation) != 1 || gen.Generation[0].Verified != 7 || gen.Generation[0].Reported != 10 || gen.Generation[0].Requested != 10 || len(gen.Evidence) != 1 || gen.Evidence[0].Status != "verified" {
		t.Fatalf("coverage %+v", gen)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v3/runs/"+source+"/evidence/"+gen.Evidence[0].ID+"/content?report_id="+source+"-report&report_version=v1", nil))
	if w.Code != 200 {
		t.Fatalf("source %d %s", w.Code, w.Body.String())
	}
	expected := w.Body.Bytes()
	var left struct{ Ref contract.Ref }
	replayCall(t, h, "comparison-datasets?project_id=shop", "expected", expected, 201, &left)
	freezeReplay(t, h, "shop", left.Ref, 422)

	return expected, left.Ref
}
func sampleCapture(t *testing.T, h http.Handler, flowPython string) contract.Ref {
	t.Helper()
	// Conversion is project-owned. Only the frozen target for each key is reachable.
	flow, err := exec.CommandContext(t.Context(), flowPython, "-I", "-c", `
import sys
from mitmproxy import connection, http, io
flow=http.HTTPFlow(connection.Client(peername=("127.0.0.1",1),sockname=("127.0.0.1",2)),connection.Server(address=None))
flow.request=http.Request.make("GET","http://original.invalid/read")
flow.response=http.Response.make(204)
io.FlowWriter(sys.stdout.buffer).add(flow)
`).Output()
	if err != nil {
		t.Fatal(err)
	}
	var sample struct{ Ref contract.Ref }
	replayCall(t, h, "samples?project_id=shop", "sample-chain", flow, 201, &sample)
	return sample.Ref
}
func replayProjectRows(t *testing.T, h http.Handler, flowPython string, expected []byte) []string {
	t.Helper()
	capture := sampleCapture(t, h, flowPython)
	var steps []any
	var order []string
	previous := ""
	for _, line := range bytes.Split(bytes.TrimSpace(expected), []byte("\n")) {
		var row struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		id := "play-" + row.ID
		step := map[string]any{"id": id, "target": "item-" + row.ID, "capability": contract.Ref{ID: capability.HTTPReplayID, Version: "v1"}, "parameters": map[string]int{"maxEntries": 1, "timeoutSeconds": 3}, "inputs": map[string]any{"sample": map[string]any{"artifact": capture}}}
		if previous != "" {
			step["dependencies"] = []map[string]string{{"step": previous, "gate": "after_success"}}
		}
		steps = append(steps, step)
		order = append(order, row.ID)
		previous = id
	}
	replayID, played := submitSampleSteps(t, h, "play", steps)
	if len(order) != 7 || played.Replay == nil || *played.Replay != (evaluation.ReplayCounts{Matched: 7}) || played.RunStatus != "completed" || len(played.Evidence) != 7 {
		t.Fatalf("delivery %+v", played)
	}
	confirmed := map[string]bool{}
	for _, e := range played.Evidence {
		var summary provider.ReplaySummary
		replayCall(t, h, "runs/"+replayID+"/evidence/"+e.ID+"/content?report_id="+replayID+"-report&report_version=v1", "", nil, 200, &summary)
		if e.Status != "verified" || len(summary.Entries) != 1 || summary.Entries[0].Status != 204 || summary.Entries[0].State != "responded" {
			t.Fatalf("unconfirmed %+v", summary)
		}
		confirmed[e.StepKey] = true
	}
	for _, id := range order {
		if !confirmed["play-"+id] {
			t.Fatal("missing response", id)
		}
	}

	return order
}
func readProjectAudit(t *testing.T, target *httptest.Server, order []string) []byte {
	t.Helper()
	resp, err := target.Client().Get(target.URL + "/audit")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	actual, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp.Status)
	}
	if len(bytes.TrimSpace(actual)) == 0 && len(order) == 0 {
		return actual
	}
	var received []string
	for _, line := range bytes.Split(bytes.TrimSpace(actual), []byte("\n")) {
		var row struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		received = append(received, row.ID)
	}
	if strings.Join(order, ",") != strings.Join(received, ",") {
		t.Fatalf("expected %v, received %v", order, received)
	}

	return actual
}
func compareProjectAudit(t *testing.T, h http.Handler, left contract.Ref, actual []byte) {
	t.Helper()
	for _, name := range []string{"matched", "duplicate"} {
		data := actual
		if name == "duplicate" {
			data = bytes.Replace(actual, []byte(`"7"`), []byte(`"6"`), 1)
		}
		var right struct{ Ref contract.Ref }
		replayCall(t, h, "comparison-datasets?project_id=shop", name, data, 201, &right)
		step := map[string]any{"id": "diff", "capability": capability.ComparisonRef, "target": "workspace",
			"parameters": map[string]any{"mapping": map[string]any{"keys": []any{map[string]string{"left": "id", "right": "id", "type": "string"}}}},
			"inputs":     map[string]any{"left": map[string]any{"artifact": left}, "right": map[string]any{"artifact": right.Ref}}}
		id, report := submitSampleSteps(t, h, name, []any{step})
		diff := report.DataComparison
		if diff == nil || name == "matched" && (diff.Missing != 0 || diff.RightDuplicates != 0 || diff.FieldCompared != 7) || name == "duplicate" && (diff.Missing != 1 || diff.RightDuplicates != 1) {
			t.Fatalf("%s: %+v", name, diff)
		}
		if len(report.Evidence) != 1 || report.Evidence[0].Status != "verified" {
			t.Fatal("missing verified difference file")
		}
		var file struct {
			Differences []struct {
				Key   []string
				Left  int `json:"left_rows"`
				Right int `json:"right_rows"`
			}
		}
		replayCall(t, h, "runs/"+id+"/evidence/"+report.Evidence[0].ID+"/content?report_id="+id+"-report&report_version=v1", "", nil, 200, &file)
		got := map[string][2]int{}
		for _, row := range file.Differences {
			if len(row.Key) != 1 {
				t.Fatal(row.Key)
			}
			got[row.Key[0]] = [2]int{row.Left, row.Right}
		}
		if name == "matched" && len(got) != 0 || name == "duplicate" && (len(file.Differences) != 2 || got["6"] != [2]int{1, 2} || got["7"] != [2]int{1, 0}) {
			t.Fatalf("wrong difference keys %v", got)
		}
	}
}

func TestSingleRunSampleChain(t *testing.T) {
	for _, mode := range []string{"matched", "duplicate", "pending", "insufficient", "fixed", "requires_success", "missing_key"} {
		t.Run(mode, func(t *testing.T) {
			h, _, python := newSampleProject(t, mode)
			capture := sampleCapture(t, h, python)
			gate := map[string]string{"step": "generate", "gate": "after_terminal"}
			keys := []string{"1", "2", "3", "4", "5", "6", "7"}
			scope := map[string]any{"step": "generate", "output": "dataset", "coverage": contract.DatasetRequirement{MinRows: 7, RequiredKeys: keys}}
			switch mode {
			case "insufficient":
				scope["coverage"] = contract.DatasetRequirement{MinRows: 8}
			case "missing_key":
				scope["coverage"] = contract.DatasetRequirement{MinRows: 7, RequiredKeys: []string{"8"}}
			case "fixed", "requires_success":
				delete(scope, "coverage")
				if mode == "requires_success" {
					gate["gate"] = "after_success"
				}
			}
			steps := []any{map[string]any{"id": "generate", "capability": capability.GeneratorRef, "target": "workspace", "parameters": map[string]any{"rows": 10, "keyField": "id"}}}
			prev := ""
			for _, key := range keys {
				deps := []any{gate}
				if prev != "" {
					deps = append(deps, map[string]string{"step": prev, "gate": "after_success"})
				}
				prev = "play-" + key
				steps = append(steps, map[string]any{"id": prev, "target": "item-" + key, "capability": contract.Ref{ID: capability.HTTPReplayID, Version: "v1"},
					"parameters": map[string]int{"maxEntries": 1, "timeoutSeconds": 3}, "dependencies": deps,
					"inputs": map[string]any{"sample": map[string]any{"artifact": capture}, "scope": scope}})
			}
			steps = append(steps, map[string]any{"id": "query", "capability": capability.GeneratorRef, "target": "audit", "parameters": map[string]any{"rows": 7, "keyField": "row"},
				"dependencies": []any{map[string]string{"step": prev, "gate": "after_success"}}},
				map[string]any{"id": "diff", "capability": capability.ComparisonRef, "target": "workspace", "dependencies": []any{gate},
					"parameters": map[string]any{"mapping": map[string]any{"keys": []any{map[string]string{"left": "id", "right": "id", "type": "string"}}}},
					"inputs":     map[string]any{"left": scope, "right": map[string]any{"step": "query", "output": "dataset"}}})
			_, report := submitSampleSteps(t, h, mode, steps)
			diff := report.DataComparison
			want := evaluation.GenerationSummary{Step: "generate", Requested: 10, Reported: 10, Verified: 7}
			if !slices.Contains(report.Generation, want) {
				t.Fatalf("lost producer coverage: %+v", report.Generation)
			}
			switch mode {
			case "insufficient", "fixed", "requires_success", "missing_key":
				if diff != nil || len(report.Generation) != 1 || len(report.Evidence) != 1 {
					t.Fatalf("unverified sample released: %+v", report)
				}
				return
			}
			if len(report.Generation) != 2 || report.Replay == nil || report.Replay.Matched != 7 || report.Replay.MissingSteps != 0 {
				t.Fatalf("incomplete chain: %+v", report)
			}
			switch mode {
			case "matched":
				if diff == nil || diff.FieldCompared != 7 || diff.Missing != 0 || diff.RightDuplicates != 0 {
					t.Fatalf("expected match: %+v", diff)
				}
			case "duplicate":
				if diff == nil || diff.RightDuplicates != 1 || diff.Missing != 1 {
					t.Fatalf("missed equal-count mismatch: %+v", diff)
				}
			case "pending":
				if diff != nil || len(report.Evidence) != 9 {
					t.Fatalf("premature comparison: %+v", report)
				}
			}
		})
	}
}
