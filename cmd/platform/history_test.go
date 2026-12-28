package main

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/retrospective"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/scenario"
)

func TestConsoleHistory(t *testing.T) {
	h, db := replayService(t, replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64)))
	for _, sql := range []string{
		`INSERT INTO scenario_versions(scenario_id,version,project_id,definition,digest,created_by,created_at) VALUES('s','v1','shop','{"name":"cart"}',repeat('a',64),'test',now())`,
		`INSERT INTO plans(plan_id,scenario_id,scenario_version,project_id,snapshot,digest,submission_generation,created_at) VALUES('p','s','v1','shop','{}',repeat('a',64),'test',now())`,
		`INSERT INTO runs(run_id,plan_id,status,accepted_at,run_deadline_at,slot_released_at,artifact_retention_ms) VALUES('run-a','p','completed',now(),now()+interval '1 minute',now(),1000)`,
		`INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,fixed_inputs,created_at,initial) VALUES('eval','run-a','v1','completed','{}',now(),true)`,
		`INSERT INTO reports VALUES('rep','v1','run-a','eval','{"dimensions":[]}',now())`,
	} {
		if _, err := db.ExecContext(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	client := func(t *testing.T) func(string, string, string, int) string {
		return func(method, path, body string, want int) string {
			t.Helper()
			req := httptest.NewRequest(method, "/api/v3/"+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
			}
			return w.Body.String()
		}
	}
	call := client(t)
	if !strings.Contains(call("GET", "runs?q=shop", "", 200), "cart") {
		t.Fatal("missing run")
	}
	draft := `{"source":"human","notes":{"title":"cart","facts":"verified"},"reports":[{"run_id":"run-a","report_id":"rep","report_version":"v1"}]}`
	t.Run("unexpected_revision_query", func(t *testing.T) {
		client(t)("POST", "retrospectives?base_version=v1", draft, 400)
	})
	var rev retrospective.Revision
	if err := json.Unmarshal([]byte(call("POST", "retrospectives", draft, 201)), &rev); err != nil {
		t.Fatal(err)
	}
	t.Run("scenario_cursor_scope", func(t *testing.T) {
		call := client(t)
		_, err := db.ExecContext(t.Context(), `INSERT INTO scenario_versions(scenario_id,version,project_id,definition,digest,created_by,created_at)
 SELECT id,'v1','books','{"name":"Sale 10%","steps":[]}',repeat('b',64),'test',now()-interval '1 day'
 FROM (VALUES ('book-a'),('book-b')) AS ids(id)`)
		if err != nil {
			t.Fatal(err)
		}
		const path = "scenarios?project_id=books&q=sale%2010%25&limit=1"
		var page scenario.HistoryPage
		if err := json.Unmarshal([]byte(call("GET", path, "", 200)), &page); err != nil || len(page.Items) != 1 || page.Next == nil || *page.Next != page.Items[0].Ref || page.Next.ID != "book-b" {
			t.Fatal(err, page)
		}
		const cursor = "&before_id=book-b&before_version=v1"
		var last scenario.HistoryPage
		if err := json.Unmarshal([]byte(call("GET", path+cursor, "", 200)), &last); err != nil || len(last.Items) != 1 || last.Items[0].Ref.ID != "book-a" || last.Next != nil {
			t.Fatal(err, last)
		}
		call("GET", "scenarios?project_id=shop"+cursor, "", 409)
		call("GET", "scenarios?q=cart"+cursor, "", 409)
	})
	t.Run("resume_event_gap", func(t *testing.T) {
		call := client(t)
		insert := func(seq int) {
			t.Helper()
			if _, err := db.ExecContext(t.Context(), `INSERT INTO run_events(run_id,seq,kind,occurred_at,observed_at,payload) VALUES('run-a',$1,'sample',now(),now(),'{}')`, seq); err != nil {
				t.Fatal(err)
			}
		}
		insert(1)
		insert(3)
		var snap struct {
			Version string `json:"event_stream_version"`
		}
		if err := json.Unmarshal([]byte(call("GET", "runs/run-a", "", 200)), &snap); err != nil {
			t.Fatal(err)
		}
		path := "runs/run-a/events?event_stream_version=" + snap.Version + "&after_seq="
		call("GET", path+"4", "", 409)
		call("GET", path+"0&limit=1", "", 200)
		gap := call("GET", path+"1", "", 503)
		if !strings.Contains(gap, "event_page_incomplete") || strings.Contains(gap, "next_after_seq") {
			t.Fatal(gap)
		}
		insert(2)
		var page struct {
			Events []struct{ Seq int64 }
			Next   int64 `json:"next_after_seq"`
			More   bool  `json:"has_more"`
		}
		if err := json.Unmarshal([]byte(call("GET", path+"1", "", 200)), &page); err != nil || len(page.Events) != 2 || page.Events[0].Seq != 2 || page.Events[1].Seq != 3 || page.Next != 3 || page.More {
			t.Fatal(err, page)
		}
		if err := json.Unmarshal([]byte(call("GET", path+"3", "", 200)), &page); err != nil || len(page.Events) != 0 || page.Next != 3 || page.More {
			t.Fatal(err, page)
		}
	})
	t.Run("ambiguous_review", func(t *testing.T) {
		for _, bad := range []string{
			strings.Replace(draft, `"report_version":`, `"report_version":"v2","report_\u0076ersion":`, 1),
			strings.Replace(draft, `"run_id":`, `"RUN_ID":"other","run_id":`, 1),
			strings.Replace(draft, `"facts":`, `"facts":"conflict","facts":`, 1),
			strings.Replace(draft, "verified", `bad\u0000text`, 1),
			`{"base_version":null,` + draft[1:],
		} {
			t.Run("reject", func(t *testing.T) { client(t)("POST", "retrospectives", bad, 400) })
		}
	})
	t.Run("history_filters", func(t *testing.T) {
		call := client(t)
		for _, path := range []string{
			"retrospectives?run_id=%zz", "retrospectives?run_id=run-a&run_id=run-b",
			"retrospectives?run_id=", "retrospectives?run_id=%00",
			"runs?offset=0&offset=20", "runs?q=shop&q=cart", "runs?offset=%zz", "runs?run_id=run-a",
		} {
			t.Run(path, func(t *testing.T) { client(t)("GET", path, "", 400) })
		}
		call("GET", "runs?q=&offset=0", "", 200)
		if strings.Contains(call("GET", "retrospectives?q=&offset=0&run_id=run-b", "", 200), rev.ID) {
			t.Error("run filter ignored")
		}
	})
	t.Run("invalid_initial_reassessment", func(t *testing.T) {
		defer func() {
			if _, err := db.ExecContext(t.Context(), `UPDATE reports SET body='{"dimensions":[]}' WHERE evaluation_id='eval'`); err != nil {
				t.Error(err)
			}
		}()
		for _, body := range []string{"null", `{"dimensions":[{"name":"execution","status":null}]}`} {
			if _, err := db.ExecContext(t.Context(), `UPDATE reports SET body=$1 WHERE evaluation_id='eval'`, body); err != nil {
				t.Fatal(err)
			}
			replayCall(t, h, "runs/run-a/reevaluate", "invalid-original", map[string]string{"rule_version": "v1"}, 503, nil)
		}
		var stored bool
		if err := db.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM requests WHERE operation='reevaluate' AND run_id='run-a')`).Scan(&stored); err != nil || stored {
			t.Fatalf("invalid report accepted for evaluation: %v %v", stored, err)
		}
	})
	t.Run("report_order", func(t *testing.T) {
		call := client(t)
		if _, err := db.ExecContext(t.Context(), `INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,fixed_inputs,created_at) VALUES('eval2','run-a','v2','completed','{}',now());
 INSERT INTO reports VALUES('rep','v2','run-a','eval2','{"dimensions":[]}',now())`); err != nil {
			t.Fatal(err)
		}
		mixed := strings.Replace(draft, `"reports":[`, `"reports":[{"run_id":"run-a","report_id":"rep","report_version":"v2"},`, 1)
		var saved retrospective.Revision
		if err := json.Unmarshal([]byte(call("POST", "retrospectives", mixed, 201)), &saved); err != nil {
			t.Fatal(err)
		}
		root := "retrospectives/" + saved.ID
		for _, deleted := range []bool{false, true} {
			if deleted {
				call("DELETE", root+"?version=v1", "", 204)
			}
			var row retrospective.Revision
			if err := json.Unmarshal([]byte(call("GET", root+"?version=v1", "", 200)), &row); err != nil {
				t.Fatal(err)
			}
			if row.Deleted != deleted || len(saved.Reports) != 2 || len(row.Reports) != 2 || row.Reports[0] != saved.Reports[0] || row.Reports[1] != saved.Reports[1] {
				t.Errorf("deleted=%t: loaded %v, saved %v", deleted, row.Reports, saved.Reports)
			}
			md := call("GET", root+"/export?version=v1", "", 200)
			first, second := strings.Index(md, "评测 `eval2`"), strings.Index(md, "评测 `eval`")
			if first < 0 || second <= first {
				t.Errorf("deleted=%t: incorrect report order in export", deleted)
			}
		}
		t.Run("changed_publication", func(t *testing.T) {
			exec := func(sql string) {
				t.Helper()
				if _, err := db.ExecContext(t.Context(), sql); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO evaluations(evaluation_id,run_id,rule_version,state,fixed_inputs,created_at)
 VALUES('replacement','run-a','v2','completed','{}',now())`)
			for _, tc := range []struct{ name, change, restore string }{
				{"evaluation", `UPDATE reports SET evaluation_id='replacement' WHERE evaluation_id='eval2'`, `UPDATE reports SET evaluation_id='eval2' WHERE evaluation_id='replacement'`},
				{"rule", `UPDATE evaluations SET rule_version='changed' WHERE evaluation_id='eval2'`, `UPDATE evaluations SET rule_version='v2' WHERE evaluation_id='eval2'`},
			} {
				exec(tc.change)
				for _, suffix := range []string{"?version=v1", "/export?version=v1"} {
					t.Run(tc.name+suffix, func(t *testing.T) { client(t)("GET", root+suffix, "", 503) })
				}
				exec(tc.restore)
			}
			exec(`DELETE FROM evaluations WHERE evaluation_id='replacement'`)
			client(t)("GET", root+"/export?version=v1", "", 200)
		})
		t.Run("unpublished_report", func(t *testing.T) {
			call := client(t)
			if _, err := db.ExecContext(t.Context(), `UPDATE evaluations SET state='failed' WHERE evaluation_id='eval2'`); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := db.ExecContext(t.Context(), `UPDATE evaluations SET state='completed' WHERE evaluation_id='eval2'`); err != nil {
					t.Error(err)
				}
			}()
			for _, path := range []string{"runs/run-a/report?version=v2", "runs/run-a/evaluations", root + "?version=v1", root + "/export?version=v1"} {
				call("GET", path, "", 503)
			}
			call("POST", "retrospectives", mixed, 503)
			call("GET", "runs/run-a/report", "", 200)
		})
		t.Run("invalid_report_body", func(t *testing.T) {
			for _, body := range []string{"null", "[]", "{}", `{"dimensions":null}`, `{"dimensions":{}}`,
				`{"dimensions":[{"name":"effect","status":"passed"},{"name":"effect","status":"failed"}]}`,
				`{"dimensions":[{"name":" ","status":"passed"}]}`,
				`{"dimensions":[{"name":"effect","status":" "}]}`,
				`{"dimensions":[{"name":"effect","status":"passed","reason":null}]}`,
				`{"dimensions":[],"evidence":{}}`} {
				if _, err := db.ExecContext(t.Context(), `UPDATE reports SET body=$1 WHERE evaluation_id='eval2'`, body); err != nil {
					t.Fatal(err)
				}
				t.Run(body+"save", func(t *testing.T) {
					count := func() int {
						var n int
						if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM retrospectives").Scan(&n); err != nil {
							t.Fatal(err)
						}
						return n
					}
					before := count()
					client(t)("POST", "retrospectives", strings.TrimSuffix(draft, "]}")+`,{"run_id":"run-a","report_id":"rep","report_version":"v2"}]}`, 503)
					if count() != before {
						t.Fatal("partial revision committed")
					}
				})
				for _, path := range []string{"runs/run-a/report?version=v2", root + "?version=v1", root + "/export?version=v1"} {
					t.Run(body+path, func(t *testing.T) { client(t)("GET", path, "", 503) })
				}
			}
			if _, err := db.ExecContext(t.Context(), `UPDATE reports SET body='{"dimensions":[]}' WHERE evaluation_id='eval2'`); err != nil {
				t.Fatal(err)
			}
		})
		// An invalid order must not silently drop or substitute a report.
		if _, err := db.ExecContext(t.Context(), `UPDATE retrospectives SET source_ref=jsonb_set(source_ref,'{report_order,0}',source_ref#>'{report_order,1}') WHERE retrospective_id=$1`, saved.ID); err != nil {
			t.Fatal(err)
		}
		call("GET", root+"?version=v1", "", 503)
		call("GET", root+"/export?version=v1", "", 503)
		// Pre-order revisions remain readable and keep their deterministic sort.
		if _, err := db.ExecContext(t.Context(), `UPDATE retrospectives SET source_ref=source_ref-'report_order' WHERE retrospective_id=$1`, saved.ID); err != nil {
			t.Fatal(err)
		}
		var legacy retrospective.Revision
		if err := json.Unmarshal([]byte(call("GET", root+"?version=v1", "", 200)), &legacy); err != nil {
			t.Fatal(err)
		}
		if len(legacy.Reports) != 2 || legacy.Reports[0].Version != "v1" || legacy.Reports[1].Version != "v2" || !legacy.Deleted {
			t.Fatalf("legacy: %+v", legacy)
		}
		call("GET", root+"/export?version=v1", "", 200)
		if _, err := db.ExecContext(t.Context(), `DELETE FROM retrospective_reports WHERE retrospective_id=$1`, saved.ID); err != nil {
			t.Fatal(err)
		}
		call("GET", root+"/export?version=v1", "", 503)
		call("GET", root+"/export?version=v99", "", 404)
	})
	update := `{"retrospective_id":"` + rev.ID + `","base_version":"v1",` + draft[1:]
	call("POST", "retrospectives", update, 201)
	if !strings.Contains(call("GET", "retrospectives?q=cart&run_id=run-a", "", 200), "v2") {
		t.Fatal("missing latest review")
	}
	path := "retrospectives/" + rev.ID + "?version="
	call("DELETE", path+"v1", "", 409)
	call("POST", "retrospectives", strings.Replace(update, `"base_version":"v1"`, `"base_version":"v2"`, 1), 201)
	conflict := call("POST", "retrospectives", update, 409)
	if !strings.Contains(conflict, `"current_version":"v3"`) {
		t.Fatalf("stale editor must receive the actual head: %s", conflict)
	}
	call("DELETE", path+"v3", "", 204)
	for _, version := range []string{"v1", "v2", "v3"} {
		var archived retrospective.Revision
		if err := json.Unmarshal([]byte(call("GET", path+version, "", 200)), &archived); err != nil {
			t.Fatal(err)
		}
		if archived.Version != version || !archived.Deleted || len(archived.Reports) != 1 {
			t.Fatalf("invalid archived review: %+v", archived)
		}
	}
	if reply := call("POST", "retrospectives", update, 409); strings.Contains(reply, "current_version") {
		t.Fatalf("deleted review advertised an editable version: %s", reply)
	}
	if strings.Contains(call("GET", "retrospectives", "", 200), rev.ID) {
		t.Fatal("deleted review still visible")
	}
	testScenarioCopyRun(t, call, db)

}

func testScenarioCopyRun(t *testing.T, call func(string, string, string, int) string, db *sql.DB) {
	t.Helper()
	draft := `{"project_id":"shop","name":"source","budget_ms":120000,"model_budget":{"limit":0},"steps":[{"id":"probe","capability":{"id":"traffic.http.record","version":"v1"},"target":"cart"}]}`
	create := func(body string) scenario.Version {
		t.Helper()
		var result scenario.Version
		if err := json.Unmarshal([]byte(call("POST", "scenarios", body, 201)), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	original := create(draft).Definition.Ref
	if _, err := db.ExecContext(t.Context(), "UPDATE plans SET scenario_id=$1,scenario_version=$2 WHERE plan_id='p'", original.ID, original.Version); err != nil {
		t.Fatal(err)
	}
	copyBody := func(ref scenario.Ref) string {
		data, err := json.Marshal(ref)
		if err != nil {
			t.Fatal(err)
		}
		return `{"from_run_id":"run-a","from":` + string(data) + "," + draft[1:]
	}
	saved := create(copyBody(original))
	if saved.Definition.FromRunID != "run-a" || saved.Definition.From == nil || *saved.Definition.From != original {
		t.Fatalf("source Run not saved: %+v", saved.Definition)
	}
	call("POST", "scenarios", copyBody(saved.Definition.Ref), 422)
	// Copying the configuration again must not inherit run-a from its parent.
	parent, err := json.Marshal(saved.Definition.Ref)
	if err != nil {
		t.Fatal(err)
	}
	next := create(`{"from":` + string(parent) + "," + draft[1:])
	if next.Definition.FromRunID != "" || next.Definition.From == nil || *next.Definition.From != saved.Definition.Ref {
		t.Fatal("incorrect immediate source")
	}
	call("POST", "scenarios", `{"from_run_id":null,"from":`+string(parent)+","+draft[1:], 400)
	id := saved.Definition.Ref.ID
	revise := `{"base_version":"v1",` + draft[1:]
	call("POST", "scenarios/"+id+"/versions", `{"from_run_id":"run-a",`+revise[1:], 422)
	var revision scenario.Version
	if err := json.Unmarshal([]byte(call("POST", "scenarios/"+id+"/versions", revise, 201)), &revision); err != nil {
		t.Fatal(err)
	}
	call("POST", "scenarios/"+id+"/versions", revise, 409)
	var compared struct{ Left, Right scenario.Version }
	path := "scenarios/compare?left_id=" + id + "&left_version=v1&right_id=" + next.Definition.Ref.ID + "&right_version=v1"
	if err := json.Unmarshal([]byte(call("GET", path, "", 200)), &compared); err != nil {
		t.Fatal(err)
	}
	if compared.Left.Digest != saved.Digest || compared.Right.Digest != next.Digest || compared.Left.Definition.FromRunID != "run-a" || compared.Right.Definition.FromRunID != "" || compared.Right.Definition.From == nil || *compared.Right.Definition.From != saved.Definition.Ref {
		t.Fatal("comparison mixed up the two sources")
	}
	// The JSON digest alone does not protect the relational copy reference.
	setOrigin := func(origin any, version any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `UPDATE scenario_versions
 SET copied_from_scenario_id=$2,copied_from_version=$3 WHERE scenario_id=$1 AND version='v1'`, id, origin, version); err != nil {
			t.Fatal(err)
		}
	}
	setOrigin(nil, nil)
	call("GET", "scenarios/"+id+"/versions/v1", "", 503)
	call("GET", path, "", 503)
	call("POST", "scenarios", `{"from":`+string(parent)+","+draft[1:], 503)
	setOrigin(next.Definition.Ref.ID, next.Definition.Ref.Version)
	call("GET", "scenarios/"+id+"/versions/v1", "", 503)
	setOrigin(original.ID, original.Version)
	call("GET", path, "", 200)
	payload := call("GET", "scenarios/"+id+"/versions/"+revision.Definition.Ref.Version, "", 200)
	var loaded scenario.Version
	if err := json.Unmarshal([]byte(payload), &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.Definition.BudgetMS == nil || *loaded.Definition.BudgetMS != 120000 || loaded.Definition.ModelBudget == nil || loaded.Definition.ModelBudget.Limit != 0 {
		t.Fatalf("saved budgets were lost: %+v", loaded.Definition)
	}
	if !strings.Contains(payload, `"from_run_id":"run-a"`) {
		t.Fatal("revision lost source Run")
	}
}
