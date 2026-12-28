package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

func TestIndependentReset(t *testing.T) {
	for _, mode := range []string{"ok", "off", "secret", "changed", "wrong", "swap", "reused", "down", "lost", "timeout", "stale", "drift", "pending", "nonce", "mount_lost", "mismatch", "failed", "missing", "expired", "shared", "mixed", "post_swap", "late_secret", "mount_stale", "mount_wrong", "mount_forged", "lease_changed", "approval_changed", "scope_changed", "prior_changed", "mount_prior", "mixed_accept"} {
		t.Run(mode, func(t *testing.T) { testK6(t, "independent_"+mode) })
	}
}

type independentResetService struct {
	mode                         string
	route                        contract.ResetRoute
	starts, reads, checks, ready atomic.Int32
}

func newIndependentReset(t *testing.T, mode string) *independentResetService {
	s := &independentResetService{mode: strings.TrimPrefix(mode, "independent_")}
	server := func(role string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var m map[string]any
			nonce := r.Header.Get("X-Task-Nonce")
			digest := strings.Repeat("af", 32)
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-"+role || nonce == "" || r.Header.Get("If-Task-Instance") != digest || json.NewDecoder(r.Body).Decode(&m) != nil || m["binding_sha256"] != digest || m["operation_id"] == nil || m["machine_id"] == nil || m["run_id"] == nil {
				t.Error("invalid reset request", role, r.URL.Path)
				w.WriteHeader(400)
				return
			}
			w.Header().Set("X-Task-Nonce", nonce)
			w.Header().Set("X-Task-Instance", digest)
			w.Header().Set("Content-Type", "application/json")
			now := time.Now().UTC().Truncate(time.Microsecond)
			a := m["action"]
			switch role + r.URL.Path {
			case "verify/v1/verify":
				m["proof_version"], m["continuous_binding"], m["checked_at"], m["valid_until"] = "v1", true, now, now.Add(time.Minute)
				if a == "clearance" {
					n := s.checks.Add(1)
					m["proof_id"], m["exclusive"], m["storage_isolated"], m["writers_stopped"] = "clearance", true, true, true
					if s.mode == "lease_changed" {
						m["lease"] = contract.Ref{ID: "unrelated", Version: "v1"}
					}
					if s.mode == "expired" {
						m["valid_until"] = now.Add(-time.Second)
					}
					if s.mode == "stale" {
						m["checked_at"] = now.Add(-time.Minute)
					}
					if s.mode == "drift" && n > 1 {
						m["proof_id"] = "different"
					}
				} else if a == "observe_target" {
					if !strings.HasPrefix(s.mode, "mount_") {
						w.WriteHeader(404)
						return
					}
					if m["handle"] != nil || m["reset_handle"] != strings.Repeat("a", 32) || m["prior_proof"] == nil {
						t.Error("invalid independent proof request")
					}
					m["proof_id"], m["services_ready"], m["baseline_matches"] = "observed", true, true
					m["root_lvm"], m["root_uuid"], m["mount_status"], m["health"] = true, "original", "root_lvm", "healthy"
					switch s.mode {
					case "mount_stale":
						m["checked_at"] = now.Add(-time.Minute)
					case "mount_wrong":
						m["root_uuid"] = "other"
					case "mount_prior":
						m["prior_proof"] = contract.Ref{ID: "unrelated", Version: "v1"}
					case "mount_forged":
						m["handle"] = "unconfirmed"
					}
				} else if a == "readiness" {
					s.ready.Add(1)
					if s.mode == "prior_changed" {
						m["prior_proof"] = contract.Ref{ID: "clearance", Version: "other"}
					}
					m["proof_id"], m["services_ready"], m["baseline_matches"] = "ready", s.mode != "down", true
				} else {
					t.Error("unexpected verification", a)
				}
			case "task/v1/tasks":
				n := s.starts.Add(1)
				if r.Header.Get("Idempotency-Key") != m["operation_id"] || n > 2 {
					t.Error("incorrect reset key or repeated start")
				}
				if s.mode == "swap" {
					w.WriteHeader(412)
					return
				}
				if s.mode == "nonce" {
					w.Header().Set("X-Task-Nonce", "previous")
				}
				if s.mode == "lost" || strings.HasPrefix(s.mode, "mount_") && n == 2 {
					c, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						c.Close()
					}
					return
				}
				if n == 1 && a == "reset" && m["clearance"] != nil {
					m["handle"] = strings.Repeat("a", 32)
					switch s.mode {
					case "approval_changed":
						m["approval"] = contract.Ref{ID: "unrelated", Version: "v1"}
					case "mixed_accept":
						m["root_lvm"] = true
					}
				} else if n == 2 && a == "check_mount" && m["reset_handle"] == strings.Repeat("a", 32) {
					m["handle"] = strings.Repeat("b", 32)
					if s.mode == "reused" {
						m["handle"] = m["reset_handle"]
					}
				} else {
					t.Error("invalid reset sequence", a)
				}
				w.WriteHeader(202)
			case "task/v1/tasks/inspect":
				n := s.reads.Add(1)
				if s.mode == "timeout" {
					select {
					case <-r.Context().Done():
					case <-time.After(5 * time.Second):
						t.Error("inspect client failed to cancel")
					}
					return
				}
				m["status"] = "ready"
				if s.mode == "pending" && n == 1 {
					m["status"] = "pending"
				}
				if s.mode == "failed" || s.mode == "missing" {
					m["status"] = s.mode
				}
				if s.mode == "scope_changed" {
					m["scope"] = contract.Ref{ID: "unrelated", Version: "v1"}
				}
				if s.mode == "mixed" {
					m["mount_status"] = "root_lvm"
				}
				if s.mode == "post_swap" {
					w.Header().Set("X-Task-Instance", strings.Repeat("b", 64))
				}
				if s.mode == "wrong" && n == 1 {
					m["machine_version"] = "different"
				}
				if a == "check_mount" {
					m["checked_at"], m["root_lvm"], m["root_uuid"], m["mount_status"], m["health"] = now, true, "original", "root_lvm", "healthy"
					if s.mode == "mismatch" {
						m["root_uuid"] = "other"
					}
				}
			default:
				t.Error("unexpected endpoint", role, r.URL.Path)
			}
			json.NewEncoder(w).Encode(m)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	s.route = contract.ResetRoute{Enabled: s.mode != "off", Origin: server("task"), VerifierOrigin: server("verify"), CredentialEnv: "PG_RESET_TOKEN_TASK", VerifierCredentialEnv: "PG_RESET_TOKEN_VERIFY", Provider: contract.Ref{ID: "http-reset", Version: "v1"}, Executor: contract.Ref{ID: "task-http", Version: "v1"}}
	if s.mode == "shared" {
		s.route.VerifierOrigin = s.route.Origin
	}
	t.Setenv(s.route.CredentialEnv, "test-task")
	t.Setenv(s.route.VerifierCredentialEnv, "test-verify")
	if s.mode == "secret" || s.mode == "late_secret" {
		t.Setenv(s.route.VerifierCredentialEnv, "")
	}
	return s
}

func (s *independentResetService) run(t *testing.T, h http.Handler, db *sql.DB, request map[string]string, hits *atomic.Int32, settings config.DatabaseSettings, service **serviceWithShutdown) {
	t.Helper()
	if s.mode == "off" || s.mode == "secret" || s.mode == "shared" {
		var refusal struct{ Field string }
		replayCall(t, h, "plans", "", request, 422, &refusal)
		if refusal.Field != "reset" || hits.Load()+s.checks.Load()+s.starts.Load() != 0 {
			t.Fatal("unavailable reset reached execution", refusal)
		}
		return
	}
	if s.mode == "late_secret" {
		t.Setenv(s.route.VerifierCredentialEnv, "test-verify")
	}
	var plan planner.PlanRef
	replayCall(t, h, "plans", "", request, 201, &plan)
	body := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
	if s.mode == "changed" {
		t.Setenv(s.route.CredentialEnv, "")
		replayCall(t, h, "runs", "test:reset", body, 422, nil)
		var count int
		if err := db.QueryRow("SELECT count(*) FROM runs").Scan(&count); err != nil || count != 0 || hits.Load()+s.checks.Load()+s.starts.Load() != 0 {
			t.Fatal("credential change admitted", err, count)
		}
		return
	}
	var run, repeat struct {
		ID string `json:"run_id"`
	}
	replayCall(t, h, "runs", "test:reset", body, 202, &run)
	replayCall(t, h, "runs", "test:reset", body, 202, &repeat)
	if run.ID == "" || run != repeat {
		t.Fatal("duplicate run")
	}
	if s.mode == "ok" {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		results := make(chan *httptest.ResponseRecorder, 4)
		for i := 0; i < cap(results); i++ {
			go func() {
				req := httptest.NewRequest(http.MethodPost, "/api/v3/runs", bytes.NewReader(data))
				req.Header.Set("Idempotency-Key", "test:reset")
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				results <- w
			}()
		}
		for i := 0; i < cap(results); i++ {
			w := <-results
			if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &repeat) != nil || run != repeat {
				t.Error("parallel replay diverged", w.Code)
			}
		}
		replayCall(t, h, "runs", "test:other", body, 409, nil)
	}
	var status string
	var released bool
	var ready int
	read := func() {
		if err := db.QueryRow(`SELECT status,slot_released_at IS NOT NULL,(SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='machine_ready') FROM runs WHERE run_id=$1`, run.ID).Scan(&status, &released, &ready); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		read()
		if released || status == "needs_review" || status == "failed" || time.Now().After(deadline) {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	t.Logf("status=%s released=%t evidence=%d starts=%d inspections=%d clearance=%d readiness=%d hits=%d", status, released, ready, s.starts.Load(), s.reads.Load(), s.checks.Load(), s.ready.Load(), hits.Load())
	if hits.Load() == 0 {
		t.Fatal("load not executed")
	}
	if s.mode == "ok" || s.mode == "pending" || s.mode == "late_secret" {
		wantReads := int32(2)
		if s.mode == "pending" {
			wantReads++
		}
		if status != "completed" || !released || ready != 1 || s.starts.Load() != 2 || s.reads.Load() != wantReads || s.checks.Load() != 5 || s.ready.Load() != 1 {
			t.Fatal("incomplete reset")
		}
		return
	}
	want := int32(1)
	if s.mode == "lease_changed" || s.mode == "stale" || s.mode == "drift" || s.mode == "expired" {
		want = 0
	}
	if s.mode == "prior_changed" || s.mode == "reused" || s.mode == "down" || strings.HasPrefix(s.mode, "mount_") || s.mode == "mismatch" {
		want = 2
	}
	if status != "needs_review" || released || ready != 0 || s.starts.Load() != want || s.checks.Load() == 0 || (s.mode == "down" || s.mode == "prior_changed") && s.ready.Load() != 1 {
		t.Fatal("unsafe reset or missing contract check")
	}
	checkObservation := func() {
		var observations int
		var unknown bool
		err := db.QueryRow(`SELECT (SELECT count(*) FROM run_events WHERE run_id=$1 AND kind='target_readiness_observed' AND payload#>>'{observation,proof,id}'='observed'),external_handle IS NULL AND status='intent_recorded' FROM attempts WHERE run_id=$1 AND operation_type='check_mount'`, run.ID).Scan(&observations, &unknown)
		expected := 0
		if s.mode == "mount_lost" {
			expected = 1
		}
		if err != nil || !unknown || observations != expected {
			t.Fatalf("target proof=%d original unknown=%t err=%v", observations, unknown, err)
		}
	}
	if strings.HasPrefix(s.mode, "mount_") {
		checkObservation()
	}
	noHandle := s.mode == "lost" || s.mode == "approval_changed" || s.mode == "mixed_accept"
	if noHandle || s.mode == "wrong" || s.mode == "mount_lost" {
		(*service).Shutdown()
		*service = nil
		reopened, conn, err := configureService(context.Background(), settings, false)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		defer reopened.(*serviceWithShutdown).Shutdown()
		if s.mode == "mount_lost" {
			checkObservation()
		}
		read()
		if s.mode == "wrong" && s.reads.Load() != 2 || noHandle && s.reads.Load() != 0 || s.mode == "mount_lost" && s.reads.Load() != 1 {
			t.Fatal("unexpected restart inspections", s.reads.Load())
		}
		if released || ready != 0 || s.starts.Load() != want {
			t.Fatal("restart replayed uncertain operation or unlocked machine")
		}
	}
}
