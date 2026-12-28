package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The directory belongs to the caller. Its URL is never put in a V3 request
// or in the worker configuration.
func callerRegistration(t *testing.T) (string, string) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/infra/api/project-deployment-overview" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected directory request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		if n != 1 {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"projects":[{"project_id":"shop","name":"test"}],"machines":[{"machine_id":"target","alias":"test","ip":"192.0.2.9"}],"deployments":[{"project_id":"shop","machine_id":"target"}]}`))
	}))
	t.Cleanup(func() {
		srv.Close()
		if calls.Load() != 2 {
			t.Errorf("directory got %d requests, expected only the two direct caller reads", calls.Load())
		}
	})
	client := srv.Client()
	client.Timeout = 2 * time.Second
	url := srv.URL + "/infra/api/project-deployment-overview"
	res, err := client.Get(url)
	proxyOK(t, err)
	defer res.Body.Close()
	var overview struct {
		Deployments []struct {
			Project string `json:"project_id"`
			Machine string `json:"machine_id"`
		}
	}
	proxyOK(t, json.NewDecoder(res.Body).Decode(&overview))
	if res.StatusCode != 200 || len(overview.Deployments) != 1 {
		t.Fatal("missing registered target")
	}
	offline, err := client.Get(url)
	proxyOK(t, err)
	defer offline.Body.Close()
	if offline.StatusCode != 503 {
		t.Fatal("directory did not go offline")
	}
	row := overview.Deployments[0]
	return row.Project, row.Machine
}
