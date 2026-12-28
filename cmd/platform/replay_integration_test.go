package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Each test owns a new schema. Never run migrations against the default search path.
func replayDatabase(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("PG_V3_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL test database")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Fragment != "" {
		t.Fatal("test database must use PostgreSQL URL syntax")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid PostgreSQL test URL")
	}
	owner := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { owner.Close() })
	schema := "flow_" + strings.ToLower(rand.Text())
	if _, err := owner.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// A cancelled pgx call can return before PostgreSQL finishes releasing
		// its locks. Wait only for this fixture's backends, not other tests.
		if err := waitForReplayDisconnect(ctx, owner, schema); err != nil {
			t.Errorf("cannot drop %s before test connections drain: %v", schema, err)
			return
		}
		if _, err := owner.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	q := u.Query()
	q.Set("search_path", schema)
	q.Set("application_name", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func waitForReplayDisconnect(ctx context.Context, owner *sql.DB, name string) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var active bool
		err := owner.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND application_name=$1
		)`, name).Scan(&active)
		if err != nil || !active {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func testDeployment(t *testing.T) string {
	t.Helper()
	store := instance.IntakeStore{Root: t.TempDir(), Generation: "test"}
	for _, action := range []string{"init", "open"} {
		if _, err := store.Update(action); err != nil {
			t.Fatal(err)
		}
	}
	return store.Root
}

func replaySettings(t *testing.T, endpoint, digest string) config.DatabaseSettings {
	t.Helper()
	preview := config.PreviewSettings{Location: config.Registration{Authority: "infra", ID: "local", Revision: "one"}, RecordingToolSHA256: digest}
	for _, p := range []string{"shop", "other"} {
		preview.Targets = append(preview.Targets, config.HTTPTarget{Registration: config.Registration{Authority: "infra", ID: p, Revision: "one"}, ProjectID: p, URL: endpoint})
	}
	return config.DatabaseSettings{StateDir: testDeployment(t), URL: replayDatabase(t), Generation: "test", ArtifactRoot: t.TempDir(), PreviewBindingsPath: replayConfig(t, preview)}
}

func replayConfig(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func replayService(t *testing.T, settings config.DatabaseSettings) (http.Handler, *sql.DB) {
	t.Helper()
	_, initDB, err := configureService(t.Context(), settings, true)
	if initDB != nil {
		initDB.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	handler, db, err := configureService(t.Context(), settings, false)
	if db != nil {
		t.Cleanup(func() { db.Close() })
	}
	if err != nil {
		t.Fatal(err)
	}
	if service, ok := handler.(*serviceWithShutdown); ok {
		service.stop = sync.OnceFunc(service.stop)
		t.Cleanup(service.Shutdown)
	}
	return handler, db
}

func replayCall(t *testing.T, h http.Handler, path, key string, payload any, status int, result any) {
	t.Helper()
	method, kind := http.MethodPost, "application/json"
	var body []byte
	switch v := payload.(type) {
	case nil:
		method = http.MethodGet
	case []byte:
		body, kind = v, "application/octet-stream"
	default:
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		body = data
	}
	req := httptest.NewRequest(method, "/api/v3/"+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", kind)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s: got %d, want %d: %.350s", path, w.Code, status, w.Body.String())
	}
	if result != nil {
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
}

func freezeReplay(t *testing.T, h http.Handler, project string, ref contract.Ref, status int, extra ...string) planner.PlanRef {
	t.Helper()
	step := map[string]any{"id": "play", "target": project, "capability": contract.Ref{ID: "traffic.http.replay", Version: "v1"}, "parameters": map[string]int{"maxEntries": 2, "timeoutSeconds": 3}, "inputs": map[string]any{"sample": map[string]any{"artifact": ref}}}
	steps := []any{step}
	for _, id := range extra {
		other := make(map[string]any, len(step))
		for key, value := range step {
			other[key] = value
		}
		other["id"] = id
		steps = append(steps, other)
	}
	var scene struct{ Configuration struct{ Ref contract.Ref } }
	replayCall(t, h, "scenarios", "", map[string]any{"project_id": project, "name": "replay", "steps": steps}, 201, &scene)
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", map[string]string{"scenario_id": scene.Configuration.Ref.ID, "scenario_version": scene.Configuration.Ref.Version}, status, &plan)
	return plan
}

func TestUploadRetryAvailability(t *testing.T) {
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64))
	_, db := replayService(t, settings)
	root := t.TempDir()
	store, err := artifact.OpenLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	index := persistence.ArtifactIndex{DB: db, Now: func() time.Time { return now }}
	pub, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	life, err := artifact.NewLifecycle(pub, index)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	transport.RegisterSamples(mux, index, pub, nil, nil)
	type receipt struct {
		Ref          contract.Ref
		Availability string
	}
	for _, state := range []string{"missing", "corrupt", "past_retention", "expired"} {
		t.Run(state, func(t *testing.T) {
			const path = "load-datasets?project_id=shop"
			raw := []byte("original")
			var saved receipt
			replayCall(t, mux, path, state, raw, 201, &saved)
			indexed, err := index.Find(t.Context(), saved.Ref)
			if err != nil || saved.Availability != "available" || indexed.ExpiresAt == nil {
				t.Fatal(saved, err)
			}
			body := filepath.Join(root, "objects", indexed.Body.Key+".body")
			switch state {
			case "missing":
				err = os.Remove(body)
			case "corrupt":
				err = os.WriteFile(body, []byte("modified"), 0600)
			default:
				now = *indexed.ExpiresAt
				if state == "expired" {
					err = life.Cleanup(t.Context(), saved.Ref)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			replayCall(t, mux, path, state, []byte("different"), 409, nil)
			for range 2 {
				var retry receipt
				replayCall(t, mux, path, state, raw, 201, &retry)
				if retry.Ref != saved.Ref || retry.Availability != state {
					t.Fatalf("retry got %+v, original %+v", retry, saved)
				}
			}
			var page struct{ Items []receipt }
			replayCall(t, mux, path+"&offset=0", "", nil, 200, &page)
			count := 0
			for _, item := range page.Items {
				if item.Ref.ID == saved.Ref.ID {
					count++
					if item.Ref != saved.Ref || item.Availability != state {
						t.Fatal(item)
					}
				}
			}
			if count != 1 {
				t.Fatalf("found %d indexed versions", count)
			}
			if state == "missing" || state == "expired" {
				if _, err := os.Stat(body); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("body unexpectedly restored: %v", err)
				}
			} else if state == "corrupt" {
				if data, err := os.ReadFile(body); err != nil || string(data) != "modified" {
					t.Fatalf("body overwritten: %v", err)
				}
			}
		})
	}
}

func TestReplaySampleAdmission(t *testing.T) {
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64))
	handler, db := replayService(t, settings)
	store, err := artifact.OpenLocalStore(settings.ArtifactRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	index := persistence.ArtifactIndex{DB: db, Now: func() time.Time { return now }}
	pub, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the upload and planning contracts without launching a tool.
	uploads := http.NewServeMux()
	transport.RegisterSamples(uploads, index, pub, func(_ context.Context, _ *os.File) ([]byte, error) { return []byte("converted"), nil }, nil)
	path := "samples?project_id=shop"
	var first, second struct {
		Ref          contract.Ref
		Availability string
	}
	raw := []byte("original")
	replayCall(t, uploads, path, "first", raw, 201, &first)
	plan := freezeReplay(t, handler, "shop", first.Ref, 201)
	freezeReplay(t, handler, "other", first.Ref, 422)
	suffix := "&file_id=" + first.Ref.ID
	replayCall(t, uploads, "samples?project_id=other"+suffix, "foreign", raw, 404, nil)
	replayCall(t, uploads, path+suffix, "second", raw, 201, &second)
	if first.Ref.Version != "1" || second.Ref.Version != "2" || second.Ref.ID != first.Ref.ID {
		t.Fatalf("wrong versions: %v %v", first, second)
	}
	snapshot, err := (persistence.Plans{DB: db}).Find(t.Context(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	input := snapshot.Execution.Steps[0].Inputs["sample"].Artifact
	if input == nil || *input != first.Ref {
		t.Fatal("new version changed frozen input")
	}
	directory, err := bootstrap.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
	if err != nil {
		t.Fatal(err)
	}
	validate := func() error { return bootstrap.ValidateTrafficPlan(t.Context(), directory, *preview, index, snapshot) }
	if err := validate(); err != nil {
		t.Fatal(err)
	}
	if snapshot.Execution.Eligibility != planner.PreviewOnly {
		t.Fatal("unbound traffic was executable")
	}
	// Exercise the planning routes with a registered execution binding and
	// without a live worker. Refresh must check both original and current state.
	registered := http.NewServeMux()
	bound := settings
	bound.RecordingExecutionPath = "test-binding"
	if err := installPreview(registered, db, bound); err != nil {
		t.Fatal(err)
	}
	var historical planner.PlanRef
	replayCall(t, registered, "plans", "", map[string]string{"scenario_id": snapshot.Scenario.ID, "scenario_version": snapshot.Scenario.Version}, 201, &historical)
	if historical.Digest == plan.Digest {
		t.Fatal("preview eligibility was not hashed")
	}
	checkRetryAndReview(t, registered, db, historical)
	replayCall(t, handler, "plans", "", map[string]string{"retry_of": "first", "source_plan_id": historical.ID}, 422, nil)
	t.Run("frozen_replay_coverage", func(t *testing.T) {
		checkFrozenReplayCoverage(t, db, freezeReplay(t, handler, "shop", first.Ref, 201, "missing"))
	})
	if _, err := db.ExecContext(t.Context(), `INSERT INTO artifacts
 (artifact_id,file_id,version,kind,schema_version,body_key,sha256,size_bytes,published_at,availability,
 request_digest,producer_run,producer_step,producer_attempt,producer_output)
 VALUES ('recorded','recorded',1,'http-capture','v1',repeat('a',32),repeat('b',64),100,now(),'available',
 repeat('c',64),'first','play','a','capture')`); err != nil {
		t.Fatal(err)
	}
	recorded := contract.Ref{ID: "recorded", Version: "1"}
	freezeReplay(t, handler, "shop", recorded, 201)
	freezeReplay(t, handler, "other", recorded, 422)
	recorded.Version = "2"
	freezeReplay(t, handler, "shop", recorded, 422)
	now = now.Add(14 * 24 * time.Hour)
	if err := validate(); !errors.Is(err, runtime.ErrUnsupportedPlan) {
		t.Fatalf("expired sample was not rejected: %v", err)
	}
	replayCall(t, uploads, path, "first", raw, 201, &first)
	if first.Availability != "past_retention" || first.Ref.Version != "1" {
		t.Fatal(first)
	}
}

func checkFrozenReplayCoverage(t *testing.T, db *sql.DB, plan planner.PlanRef) {
	t.Helper()
	ctx := t.Context()
	runs := persistence.Runs{DB: db}
	_, err := runs.Accept(ctx, persistence.Admission{
		RunID: "coverage", Source: "api", RequestID: "coverage", IdempotencyKey: "g:coverage",
		PlanGeneration: plan.Generation, AcceptedAt: time.Now(), ArtifactRetention: time.Hour,
		Submission: persistence.Submission{PlanID: plan.ID, PlanDigest: plan.Digest},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Seed terminal step facts to exercise aggregation without launching tools.
	if _, err := db.ExecContext(ctx, `UPDATE step_runs SET status=CASE WHEN step_key='play' THEN 'succeeded' ELSE 'skipped' END,
 ended_at=now() WHERE run_id='coverage'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,kind,occurred_at,observed_at,payload)
 SELECT 'coverage', base.seq+v.n, v.step, 'step_finished', now(), now(), v.fact::jsonb
 FROM (SELECT COALESCE(max(seq),0) AS seq FROM run_events WHERE run_id='coverage') base
 CROSS JOIN (VALUES (1,'play','{"status":"succeeded","result":{"evidence_id":"fixture-replay","replay":{"matched":1}}}'),
 (2,'missing','{"status":"skipped","result":{"skipped":true,"failure_code":"dependency_blocked"}}')) AS v(n,step,fact)`); err != nil {
		t.Fatal(err)
	}
	if err := runs.CompleteTrafficRun(ctx, "coverage", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	var matched, missing int
	var status string
	err = db.QueryRowContext(ctx, `SELECT fixed_inputs#>>'{replay,matched}',fixed_inputs#>>'{replay,missing_steps}',fixed_inputs->>'run_status'
 FROM evaluations WHERE run_id='coverage' AND initial`).Scan(&matched, &missing, &status)
	if err != nil || matched != 1 || missing != 1 || status != "completed" {
		t.Fatalf("fixed inputs matched=%d missing=%d run_status=%s err=%v", matched, missing, status, err)
	}
}
