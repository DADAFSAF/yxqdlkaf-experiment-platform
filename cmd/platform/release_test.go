package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

func TestReleaseManifestMatchesInstalledApp(t *testing.T) {
	id := releaseIdentity{Project: releaseProject, Source: strings.Repeat("1", 40), Architecture: "x86_64", Binary: strings.Repeat("a", 64)}
	raw := fmt.Sprintf(`{"schema_version":"release-manifest/1","project":"%s","deployment_type":"systemd_binary",
		"sources":{"experiment":"%s"},"built_at":"2026-12-19T12:00:00Z","target":{"os":"linux","architecture":"x86_64"},
		"runtime":{"linkage":"static","entrypoint":"app","data_changes":"none"},"sha256":"%s"}`, id.Project, id.Source, id.Binary)
	file := filepath.Join(t.TempDir(), "manifest.json")
	for _, tc := range []struct{ from, to string }{
		{"", ""}, {releaseProject, "other"}, {"systemd_binary", "other"}, {"x86_64", "aarch64"}, {"linux", "windows"},
		{"static", "dynamic"}, {"none", "auto"}, {id.Source, strings.Repeat("2", 40)}, {id.Binary, strings.Repeat("b", 64)},
		{"experiment", "other"}, {`"experiment":`, `"experiment":"previous","experiment":`}, {"release-manifest/1", "release-manifest/2"}, {`"app"`, `"other"`},
		{`"schema_version"`, `"extra":0,"schema_version"`}, {"2026-12-19T12:00:00Z", "broken"},
	} {
		input := strings.Replace(raw, tc.from, tc.to, 1)
		if err := os.WriteFile(file, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		var m releaseManifest
		valid := readReleaseFile(file, &m) == nil && m.matches(id)
		if valid != (input == raw) {
			t.Errorf("unexpected acceptance=%v for %s", valid, tc.from)
		}
	}
}

func TestReleaseCatalogBindsPathsAndBothKindsOfYAML(t *testing.T) {
	digest := func(a, b, name string) string {
		t.Helper()
		s := fstest.MapFS{"capabilities/a.yaml": {Data: []byte(a)}, "providers/" + name: {Data: []byte(b)}}
		v, err := catalogSHA(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	original := digest("a", "b", "b.yaml")
	if original != digest("a", "b", "b.yaml") || original == digest("a2", "b", "b.yaml") ||
		original == digest("a", "b2", "b.yaml") || original == digest("a", "b", "c.yaml") {
		t.Fatal("catalog identity ignored path or content")
	}
}

func TestVerifyPausedListener(t *testing.T) {
	candidate := releaseIdentity{Binary: "approved", Catalog: "catalog"}
	for _, name := range []string{"old-exe", "old-catalog", "old-generation", "wrong-root", "no-proof", "cached", "busy", "pending", "recovering", "unconfirmed", "not-ready", "redirect", "missing-status", "repeated-proof", "repeated-busy", "repeated-status", "folded-status", "valid"} {
		t.Run(name, func(t *testing.T) {
			store := instance.IntakeStore{Root: t.TempDir(), Generation: "g1"}
			if _, err := store.Update("init"); err != nil {
				t.Fatal(err)
			}
			root, err := releaseRoot(store.Root)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				challenge := r.Header.Get(releaseHeader)
				if challenge == "" || r.URL.Path != "/readyz" || r.Method != http.MethodGet {
					t.Error("unexpected release probe")
				}
				id, dir, g := candidate, root, store.Generation
				state := runtime.IntakeStatus{Paused: true, PauseConfirmed: true}
				switch name {
				case "old-exe":
					id.Binary = "previous"
				case "old-catalog":
					id.Catalog = "other"
				case "old-generation":
					g = "previous"
				case "wrong-root":
					dir += "-other"
				case "cached":
					challenge = "cached"
				case "busy":
					state.Busy = true
				case "pending":
					state.AdmissionPending = true
				case "recovering":
					state.RecoveryPending = true
				case "unconfirmed":
					state.PauseConfirmed = false
				case "not-ready":
					w.WriteHeader(503)
					return
				case "redirect":
					http.Redirect(w, r, "/readyz", 307)
					return
				}
				if name != "no-proof" {
					w.Header().Set(releaseHeader, releaseProof(id, dir, g, challenge))
				}
				switch name {
				case "repeated-proof":
					w.Header().Add(releaseHeader, "different-process")
				case "repeated-busy":
					fmt.Fprint(w, `{"status":"ready","intake":{"paused":true,"pause_confirmed":true,"admission_pending":false,"recovery_pending":false,"busy":true,"busy":false}}`)
					return
				case "folded-status":
					fmt.Fprint(w, `{"status":"not_ready","\u017ftatus":"ready","intake":{"paused":true,"pause_confirmed":true,"admission_pending":false,"recovery_pending":false,"busy":false}}`)
					return
				case "repeated-status":
					fmt.Fprint(w, `{"status":"not_ready","status":"ready","intake":{"paused":true,"pause_confirmed":true,"admission_pending":false,"recovery_pending":false,"busy":false}}`)
					return
				}
				if name == "missing-status" {
					fmt.Fprint(w, `{"status":"ready","intake":{"paused":true,"pause_confirmed":true}}`)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "ready", "intake": state})
			}))
			defer s.Close()
			_, err = store.VerifyPaused(true, func() error { return verifyListener(t.Context(), s.URL, store, candidate) })
			paused, readErr := store.Paused()
			if (err == nil) != (name == "valid") || paused != (name != "valid") || readErr != nil || calls.Load() != 1 {
				t.Fatalf("err=%v paused=%t read=%v probes=%d", err, paused, readErr, calls.Load())
			}
		})
	}
}

func TestReleaseInterruptedProbe(t *testing.T) {
	store := instance.IntakeStore{Root: t.TempDir(), Generation: "g1"}
	if _, err := store.Update("init"); err != nil {
		t.Fatal(err)
	}
	root, err := releaseRoot(store.Root)
	if err != nil {
		t.Fatal(err)
	}
	id := releaseIdentity{Binary: "app", Catalog: "catalog"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	var probes atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(releaseHeader, releaseProof(id, root, store.Generation, r.Header.Get(releaseHeader)))
		if probes.Add(1) == 1 {
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ready", "intake": runtime.IntakeStatus{Paused: true, PauseConfirmed: true}})
	}))
	defer s.Close()
	result := make(chan error, 1)
	go func() {
		_, err := store.VerifyPaused(true, func() error { return verifyListener(ctx, s.URL, store, id) })
		result <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("probe never arrived")
	}
	if _, err := store.VerifyPaused(true, func() error { return nil }); err == nil {
		t.Error("another decision bypassed the pending check")
	}
	cancel()
	if err := <-result; err == nil {
		t.Fatal("interrupted response authorized opening")
	}
	check := func() error { return verifyListener(t.Context(), s.URL, store, id) }
	if st, err := store.VerifyPaused(false, check); err != nil || st.Intake != "paused" {
		t.Fatalf("check after interruption: %v, %v", st, err)
	}
	if st, err := store.VerifyPaused(true, check); err != nil || st.Intake != "open" || probes.Load() != 3 {
		t.Fatalf("fresh proof required to reopen: %v, %v, probes=%d", st, err, probes.Load())
	}
}
