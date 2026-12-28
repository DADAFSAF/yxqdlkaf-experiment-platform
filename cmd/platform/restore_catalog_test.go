package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
)

// Schema-only restores allow historical queries, but cannot certify a point.
func TestRestoreCatalogOutage(t *testing.T) {
	s := config.DatabaseSettings{URL: replayDatabase(t), StateDir: t.TempDir(), Generation: "copy"}
	_, setup, err := configureService(t.Context(), s, true)
	if setup != nil {
		setup.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	unavailable := errors.New("invalid execution registration")
	broken := func() (*catalog.Catalog, error) { return nil, unavailable }
	t.Run("interrupted", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		settings := s
		settings.ReadOnly = true
		h, db, err := configureWithCatalog(ctx, settings, false, func() (*catalog.Catalog, error) {
			cancel()
			return nil, unavailable
		})
		if db != nil {
			defer db.Close()
		}
		if h != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted restore published a handler or lost cancellation: %v", err)
		}
	})
	for _, tc := range []struct {
		name              string
		isolated, healthy bool
	}{
		{"live", false, false},
		{"history", true, false},
		{"restart", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := s
			settings.ReadOnly = tc.isolated
			open := configureService
			if !tc.healthy {
				open = func(ctx context.Context, cfg config.DatabaseSettings, init bool) (http.Handler, *sql.DB, error) {
					return configureWithCatalog(ctx, cfg, init, broken)
				}
			}
			h, db, err := open(t.Context(), settings, false)
			if db != nil {
				defer db.Close()
			}
			if !tc.isolated {
				if !errors.Is(err, unavailable) || h != nil {
					t.Fatalf("live deployment ignored catalog failure: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("incomplete point reported ready: %d", w.Code)
			}
			replayCall(t, h, "scenarios", "", nil, 200, nil)
			replayCall(t, h, "runs", "", nil, 200, nil)
			replayCall(t, h, "plans", "", struct{}{}, 503, nil)
			replayCall(t, h, "runs", "copy:key", struct{}{}, 503, nil)
			for _, path := range []string{"capabilities", "capabilities/traffic.http.record/versions/v1"} {
				if tc.healthy {
					replayCall(t, h, path, "", nil, 200, nil)
					continue
				}
				var result struct{ Code string }
				replayCall(t, h, path, "", nil, 503, &result)
				if result.Code != "catalog_unavailable" {
					t.Fatalf("catalog failure reported as %q", result.Code)
				}
			}
		})
	}
}
