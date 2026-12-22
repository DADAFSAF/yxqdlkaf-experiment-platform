package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestScenarioWriteReceipts(t *testing.T) {
	for _, tc := range []struct{ command, body, receipt string }{
		{"create -", `{"project_id":"shop","from":{"id":"s","version":"v1"},"from_run_id":"r"}`,
			`{"configuration":{"project_id":"shop","ref":{"id":"abc","version":"v1"},"from":{"id":"s","version":"v1"},"from_run_id":"r"}}`},
		{"revise abc -", `{"project_id":"shop","base_version":"v1"}`,
			`{"base_version":"v1","configuration":{"project_id":"shop","ref":{"id":"abc","version":"v2"},"from":{"id":"s","version":"v1"},"from_run_id":"r"}}`},
	} {
		t.Run(tc.command, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, tc.receipt)
			}))
			defer s.Close()
			code, out, diag := invoke(t, s, tc.body, strings.Fields(tc.command)...)
			if code != 0 || strings.TrimSpace(out) != tc.receipt {
				t.Fatal(code, out, diag)
			}
		})
	}
}

func TestAmbiguousWritesNeverReplayOrPublishPartialReceipts(t *testing.T) {
	plan := `{"plan_id":"abc","digest":"` + strings.Repeat("a", 64) + `","submission_generation":"g1"}`
	for _, tc := range []struct {
		name, command, input, response string
		status                         int
	}{
		{"lost after submit", "submit --key k -", plan, "", 0},
		{"lost after save", "create -", "{}", "", 0},
		{"truncated", "submit --key k -", plan, `{"run_id":"abc"`, 202},
		{"empty receipt", "submit --key k -", plan, `{}`, 202},
		{"retry returned original run", "submit --key k --retry-of old -", plan, `{"run_id":"old","status":"failed"}`, 202},
		{"wrong status", "submit --key k -", plan, `{"run_id":"abc","status":"accepted"}`, 200},
		{"wrong first version", "create -", `{"project_id":"shop"}`, `{"configuration":{"project_id":"shop","ref":{"id":"abc","version":"v2"}}}`, 201},
		{"wrong project", "create -", `{"project_id":"shop"}`, `{"configuration":{"project_id":"other","ref":{"id":"abc","version":"v1"}}}`, 201},
		{"lost run lineage", "create -", `{"project_id":"shop","from":{"id":"s","version":"v1"},"from_run_id":"r"}`, `{"configuration":{"project_id":"shop","ref":{"id":"abc","version":"v1"},"from":{"id":"s","version":"v1"}}}`, 201},
		{"wrong base", "revise abc -", `{"project_id":"shop","base_version":"v1"}`, `{"base_version":"other","configuration":{"project_id":"shop","ref":{"id":"abc","version":"v2"}}}`, 201},
		{"bad revision", "revise abc -", "{}", `{"configuration":{"ref":{"id":"other","version":"v2"}}}`, 201},
		{"gateway", "create -", "{}", "<html>gateway error</html>", 502},
		{"commit unknown", "submit --key k -", plan, `{"code":"persistence_unavailable"}`, 503},
		{"mismatched cancellation", "cancel --event-stream-version " + strings.Repeat("b", 64) + " --key stop --reason manual abc", "", `{"run_id":"other","request_id":"r","status":"running"}`, 202},
		{"premature terminal", "cancel --event-stream-version " + strings.Repeat("b", 64) + " --key stop --reason manual abc", "", `{"run_id":"abc","request_id":"r","status":"cancelled"}`, 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				count.Add(1)
				if tc.status == 0 {
					conn, _, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.response)
			}))
			defer s.Close()
			code, out, diag := invoke(t, s, tc.input, strings.Fields(tc.command)...)
			if code == 0 || out != "" || !strings.Contains(diag, "outcome unconfirmed") || count.Load() != 1 {
				t.Fatal(code, out, diag, count.Load())
			}
			if tc.status == 503 && !strings.Contains(diag, "HTTP 503: "+tc.response) {
				t.Fatal(diag)
			}
		})
	}
}

func TestExplicitRetryAndRecoveryUseIdenticalSubmission(t *testing.T) {
	digest := strings.Repeat("a", 64)
	plan := `{"plan_id":"abc","digest":"` + digest + `","submission_generation":"g1"}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.RequestURI() != "/api/v3/runs" || r.Header.Get("Idempotency-Key") != "g1:next" ||
			string(body) != `{"plan_digest":"`+digest+`","plan_id":"abc","retry_of":"old"}` {
			t.Error(r.URL, string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(503)
		io.WriteString(w, `{"code":"run_intake_paused"}`)
	}))
	defer s.Close()
	for range 2 {
		code, out, diag := invoke(t, s, plan, "submit", "--key", "next", "--retry-of", "old", "-")
		if code == 0 || out != "" || !strings.Contains(diag, "HTTP 503") || !strings.Contains(diag, "run_intake_paused") || strings.Contains(diag, "unconfirmed") {
			t.Fatal(code, out, diag)
		}
	}
}

func TestReconciliationUsesOriginalRunAndReceipt(t *testing.T) {
	const input = `{"operation_id":"op","receipt_seq":12}`
	const result = `{"run_id":"r","reconcile_id":"id","state":"pending","operation_id":"op"}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.RequestURI() {
		case "POST /api/v3/runs/r/reconcile":
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != input || r.Header.Get("Idempotency-Key") != "key" {
				t.Error("changed reconciliation")
			}
			w.WriteHeader(202)
		case "GET /api/v3/runs/r/reconciliations/id", "GET /api/v3/runs/r/reconciliations/other":
			if r.Header.Get("Idempotency-Key") != "" {
				t.Error("key on query")
			}
		default:
			t.Error(r.URL)
		}
		io.WriteString(w, result)
	}))
	defer s.Close()
	for _, cmd := range []string{"reconcile --key key r -", "reconciliation r id"} {
		if code, out, diag := invoke(t, s, input, strings.Fields(cmd)...); code != 0 || out != result {
			t.Fatal(code, out, diag)
		}
	}
	if code, out, _ := invoke(t, s, "", "reconciliation", "r", "other"); code == 0 || out != "" {
		t.Fatal("wrong reconciliation")
	}
}

func TestDialFailureIsNotAnUnconfirmedWrite(t *testing.T) {
	client := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: errors.New("unreachable")}
	}}}
	c, err := parse([]string{"create", "-"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.execute(t.Context(), client, strings.NewReader("{}"), io.Discard); err == nil || !strings.Contains(err.Error(), "request not sent") {
		t.Fatal(err)
	}
}

func TestRejectCrossedReadResponses(t *testing.T) {
	stream := strings.Repeat("a", 64)
	for _, tc := range []struct{ command, reply string }{
		{"report r", `{"run_id":"r","report_id":"r-report","version":"v2"}`},
		{"report --version v2 r", `{"run_id":"r","report_id":"other-report","version":"v2"}`},
		{"evaluations r", `[{"run_id":"other","evaluation_id":"e","state":"completed"}]`},
		{"evidence r sample", `{"run_id":"r","evidence_id":"other"}`},
		{"evidence r sample", `{"run_id":"other","evidence_id":"sample"}`},
		{"capability cap v1", `{"metadata":{"id":"cap","version":"v2"}}`},
		{"compare --left-id a --left-version v1 --right-id b --right-version v2", `{"left":{"configuration":{"ref":{"id":"b","version":"v2"}}},"right":{"configuration":{"ref":{"id":"a","version":"v1"}}}}`},
		{"scenario s v1", `{"configuration":{"ref":{"id":"s","version":"v2"}}}`},
		{"plan p", `{"plan_id":"other","digest":"` + stream + `","submission_generation":"g1"}`},
		{"run r", `{"run_id":"other","plan_id":"p","event_stream_version":"` + stream + `","status":"running"}`},
		{"report --version v1 r", `{"run_id":"r","report_id":"r-report","version":"v2"}`},
		{"events --event-stream-version " + stream + " r", `{"events":[],"event_stream_version":"` + strings.Repeat("b", 64) + `"}`},
		{"review --version v1 review1", `{"retrospective_id":"review2","version":"v1"}`},
	} {
		t.Run(tc.command, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.reply)
			}))
			defer s.Close()
			code, out, diag := invoke(t, s, "", strings.Fields(tc.command)...)
			if code != 1 || out != "" || strings.Contains(diag, "unconfirmed") {
				t.Fatal(code, out, diag)
			}
		})
	}
}

func TestEventPageCursor(t *testing.T) {
	stream := strings.Repeat("a", 64)
	c, err := parse([]string{"events", "--event-stream-version", stream, "--after-seq", "4", "--limit", "2", "r"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := c.request(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		fields string
		valid  bool
	}{
		{`"events":[],"next_after_seq":4,"has_more":false`, true},
		{`"events":[{"seq":5},{"seq":6}],"next_after_seq":6,"has_more":true`, true},
		{`"events":[{"seq":5},{"seq":7}],"next_after_seq":7,"has_more":true`, false},
		{`"events":[{"seq":6}],"next_after_seq":6,"has_more":false`, false},
		{`"events":[],"next_after_seq":5,"has_more":false`, false},
		{`"events":[],"next_after_seq":4,"has_more":true`, false},
		{`"events":[{"seq":4}],"next_after_seq":4,"has_more":false`, false},
		{`"events":[{"seq":7},{"seq":6}],"next_after_seq":6,"has_more":false`, false},
		{`"events":[{"seq":5},{"seq":5}],"next_after_seq":5,"has_more":false`, false},
		{`"events":[{"seq":5}],"next_after_seq":6,"has_more":false`, false},
		{`"events":[{"seq":5},{"seq":6},{"seq":7}],"next_after_seq":7,"has_more":false`, false},
		{`"events":[]`, false},
	} {
		raw := []byte(`{"event_stream_version":"` + stream + `",` + tc.fields + "}")
		if c.validResponse(req, 200, raw) != tc.valid {
			t.Errorf("cursor %s want %v", tc.fields, tc.valid)
		}
	}
}

func TestAmbiguousPlanNeverSent(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected submission") }))
	defer s.Close()
	base := `{"plan_id":"a","submission_generation":"g","digest":"` + strings.Repeat("b", 64) + `"`
	for _, extra := range []string{`"plan_id":"b"`, `"PLAN_ID":"b"`, `"digest":null`, `"submission_generation":"other"`, `"plan_\u0069d":"a"`} {
		input := base + "," + extra + "}"
		if code, out, _ := invoke(t, s, input, "submit", "--key", "key", "-"); code == 0 || out != "" {
			t.Fatal(extra)
		}
	}
}
