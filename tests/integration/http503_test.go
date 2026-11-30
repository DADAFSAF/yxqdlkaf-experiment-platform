package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/experiment"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/fault"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/httpapi"
)

const (
	token    = "test-local-operator-token-0123456789"
	runsPath = "/api/v1/fault/runs"
)

func startServer(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	fixture, err := fault.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := fixture.Close(); err != nil {
			t.Error(err)
		}
	})
	service, err := experiment.Open(context.Background(), dir, fixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(httpapi.Handler(service, token))
	t.Cleanup(server.Close)
	return server
}

func assertReady(t *testing.T, server *httptest.Server) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/readyz", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || body.Status != "ready" {
		t.Fatal(response.StatusCode, body)
	}
}

func request(t *testing.T, server *httptest.Server, method, path, bearer string, body []byte, status int) experiment.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, server.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.StatusCode, status, raw)
	}

	var run experiment.Run
	if err := json.Unmarshal(raw, &run); err != nil {
		t.Fatal(err)
	}
	return run
}

func parameters(t *testing.T, duration int) []byte {
	t.Helper()
	body, err := json.Marshal(experiment.Parameters{
		TargetID: experiment.FixtureTarget, ScenarioID: experiment.HTTP503,
		InjectionDurationMS: duration, ClientTimeoutMS: 500, RuleTTLMS: duration + 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func waitFor(t *testing.T, server *httptest.Server, id string, condition func(experiment.Run) bool) experiment.Run {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		run := request(t, server, http.MethodGet, runsPath+"/"+id, token, nil, http.StatusOK)
		if condition(run) {
			return run
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("experiment did not reach expected state: %+v", run)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func assertEvidence(t *testing.T, run experiment.Run, expectedState string) {
	t.Helper()
	if run.Status != expectedState || run.Cleanup != "verified" {
		t.Fatalf("unexpected run state: %+v", run)
	}
	for _, probe := range []struct {
		evidence *experiment.Evidence
		status   int
	}{{run.Baseline, 200}, {run.Injection, 503}, {run.Recovery, 200}} {
		if probe.evidence == nil || probe.evidence.ActualStatus != probe.status ||
			probe.evidence.ExpectedStatus != probe.status || probe.evidence.Error != "" {
			t.Fatalf("expected HTTP %d, got %+v", probe.status, probe.evidence)
		}
	}
}

func TestHTTP503EndsWithRestoredResponseAndCanRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs")
	var id string
	t.Run("first instance", func(t *testing.T) {
		server := startServer(t, dir)
		run := request(t, server, http.MethodPost, runsPath, token, parameters(t, 100), http.StatusAccepted)
		id = run.ID
		finished := waitFor(t, server, id, func(r experiment.Run) bool { return r.FinishedAt != nil })
		assertEvidence(t, finished, "completed")
	})
	t.Run("next instance", func(t *testing.T) {
		server := startServer(t, dir)
		assertEvidence(t, request(t, server, http.MethodGet, runsPath+"/"+id, token, nil, http.StatusOK), "completed")
		retry := request(t, server, http.MethodPost, runsPath+"/"+id+"/retry", token, nil, http.StatusAccepted)
		if retry.RetryOf != id || retry.ID == id {
			t.Fatalf("retry lost its association: %+v", retry)
		}
		assertEvidence(t, waitFor(t, server, retry.ID, func(r experiment.Run) bool { return r.FinishedAt != nil }), "completed")
	})
}

func TestStopAndAdmissionUseTheSameExecutionSlot(t *testing.T) {
	server := startServer(t, t.TempDir())
	body := parameters(t, 10_000)
	request(t, server, http.MethodPost, runsPath, "", body, http.StatusUnauthorized)
	request(t, server, http.MethodPost, runsPath, token, []byte(`{"target_id":"arbitrary","url":"http://example.com"}`), http.StatusBadRequest)
	run := request(t, server, http.MethodPost, runsPath, token, body, http.StatusAccepted)
	waitFor(t, server, run.ID, func(r experiment.Run) bool { return r.Status == "injected" })
	assertReady(t, server)
	request(t, server, http.MethodPost, runsPath, token, body, http.StatusConflict)
	request(t, server, http.MethodPost, runsPath+"/"+run.ID+"/stop", token, nil, http.StatusOK)
	finished := waitFor(t, server, run.ID, func(r experiment.Run) bool { return r.FinishedAt != nil })
	assertEvidence(t, finished, "cancelled")
	request(t, server, http.MethodPost, runsPath+"/"+run.ID+"/stop", token, nil, http.StatusOK)
	restarted := request(t, server, http.MethodPost, runsPath, token, parameters(t, 100), http.StatusAccepted)
	assertEvidence(t, waitFor(t, server, restarted.ID, func(r experiment.Run) bool { return r.FinishedAt != nil }), "completed")
}

func TestReadinessUsesRegisteredReadyContract(t *testing.T) {
	server := startServer(t, t.TempDir())
	assertReady(t, server)
}

func TestReadinessRejectsUnavailableFixture(t *testing.T) {
	fixture, err := fault.Listen()
	if err != nil {
		t.Fatal(err)
	}
	service, err := experiment.Open(context.Background(), t.TempDir(), fixture)
	if err != nil {
		_ = fixture.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := fixture.Close(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.Handler(service, token))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/readyz", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatal(response.StatusCode)
	}
}
