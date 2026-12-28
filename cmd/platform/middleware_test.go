package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func TestRetiredBindingsAreNeverDispatched(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	dir, err := bootstrap.LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	if err := transport.RegisterPreview(mux, dir, nil, 100, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"infra.middleware.preflight", "infra.middleware.deploy", "agent.harness.task"} {
		replayCall(t, mux, "capabilities/"+id+"/versions/v1", "", nil, 404, nil)
	}
	for _, settings := range []config.PreviewSettings{
		{Middleware: []config.MiddlewareRoute{{Origin: server.URL}}},
		{MiddlewareExecution: true},
		{Harness: &config.HarnessSettings{BaseURL: server.URL}},
	} {
		if _, err := bootstrap.RecordingPreview(dir, nil, planner.Freezer{}, settings, nil); err == nil {
			t.Fatal("legacy settings accepted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("retired endpoint contacted")
	}
}
