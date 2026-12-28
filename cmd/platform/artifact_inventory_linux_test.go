package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestStartupArtifactInventory(t *testing.T) {
	settings := replaySettings(t, "http://127.0.0.1:18001/frozen", strings.Repeat("a", 64))
	// Keep the same database and volume across a full service restart.
	var missing, truncated, intact contract.Ref
	original := make(map[contract.Ref]string)
	objects := filepath.Join(settings.ArtifactRoot, "objects")
	orphan := strings.Repeat("a", 32)
	t.Run("publish", func(t *testing.T) {
		h, db := replayService(t, settings)
		for i, ref := range []*contract.Ref{&missing, &truncated, &intact} {
			var receipt struct{ Ref contract.Ref }
			replayCall(t, h, "project-scripts?project_id=shop", []string{"gone", "short", "valid"}[i], []byte("print(42)"), 201, &receipt)
			*ref = receipt.Ref
			item, err := (persistence.ArtifactIndex{DB: db}).Find(t.Context(), receipt.Ref)
			if err != nil {
				t.Fatal(err)
			}
			original[receipt.Ref] = item.Body.SHA256
			path := filepath.Join(objects, item.Body.Key+".body")
			switch i {
			case 0:
				err = os.Remove(path)
			case 1:
				err = os.Truncate(path, 1)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	})
	if t.Failed() {
		return
	}
	for _, name := range []string{orphan + ".body", ".unfinished.partial"} {
		if err := os.WriteFile(filepath.Join(objects, name), []byte("not registered"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	defer slog.SetDefault(previous)
	h, db := replayService(t, settings)
	slog.SetDefault(previous)
	for _, token := range []string{orphan, missing.ID, truncated.ID, `"orphan_count":1`, `"missing_count":1`, `"corrupt_count":1`} {
		if !strings.Contains(output.String(), token) {
			t.Errorf("startup omitted %s: %s", token, output.String())
		}
	}
	if strings.Contains(output.String(), intact.ID) || strings.Contains(output.String(), "not registered") {
		t.Error("unexpected startup diagnostic")
	}
	if _, err := os.Stat(filepath.Join(objects, orphan+".body")); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM artifacts WHERE availability='available'").Scan(&count); err != nil || count != 3 {
		t.Fatalf("inventory changed indexed availability: %d %v", count, err)
	}
	for _, tc := range []struct {
		ref    contract.Ref
		want   string
		status int
	}{{missing, "missing", 409}, {truncated, "corrupt", 409}, {intact, "available", 200}} {
		path := "project-scripts/" + tc.ref.ID + "/versions/" + tc.ref.Version + "?project_id=shop"
		for range 2 {
			replayCall(t, h, path, "", nil, tc.status, nil)
		}
		item, err := (persistence.ArtifactIndex{DB: db}).Find(t.Context(), tc.ref)
		if err != nil || item.Availability != tc.want || item.Body.SizeBytes != 9 || item.Body.SHA256 != original[tc.ref] {
			t.Fatalf("lost original expectation: state %s err %v", item.Availability, err)
		}
	}
}
