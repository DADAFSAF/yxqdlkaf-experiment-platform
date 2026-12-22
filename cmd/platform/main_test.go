package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
)

func TestPlatformHandlerExposesProbesOnly(t *testing.T) {
	handler := platformHandler()
	tests := []struct {
		name   string
		method string
		path   string
		status int
	}{
		{"health", http.MethodGet, "/healthz", http.StatusOK},
		{"not ready before V3 wiring", http.MethodGet, "/readyz", http.StatusServiceUnavailable},
		{"legacy target", http.MethodGet, "/api/v1/fault/target", http.StatusNotFound},
		{"legacy start", http.MethodPost, "/api/v1/fault/runs", http.StatusNotFound},
		{"legacy query", http.MethodGet, "/api/v1/fault/runs/old", http.StatusNotFound},
		{"legacy stop", http.MethodPost, "/api/v1/fault/runs/old/stop", http.StatusNotFound},
		{"legacy retry", http.MethodPost, "/api/v1/fault/runs/old/retry", http.StatusNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(test.method, test.path, nil))
			if response.Code != test.status {
				t.Errorf("%s %s returned %d, want %d", test.method, test.path, response.Code, test.status)
			}
		})
	}
}

func TestRunRejectsDuplicateInstanceBeforeListening(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("native instance lock not supported on this host")
	}
	dir := t.TempDir()
	lock, err := instance.TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	// An invalid port would fail differently if the server tried to listen first.
	if err := run(t.Context(), -1, dir, false); !errors.Is(err, instance.ErrAlreadyHeld) {
		t.Fatalf("run did not fail first on the held instance lock: %v", err)
	}
}
