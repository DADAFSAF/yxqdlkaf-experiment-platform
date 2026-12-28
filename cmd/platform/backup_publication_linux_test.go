package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

// Simulate a process dying after it synced the private point but before rename.
// Its contents and ID are valid, but an alias must not stand in for publication.
func TestPublishedBackupAliases(t *testing.T) {
	parent := t.TempDir()
	draft, err := os.MkdirTemp(parent, ".partial-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(draft, "objects"), 0700); err != nil {
		t.Fatal(err)
	}
	dump := []byte("private snapshot")
	if err := os.WriteFile(filepath.Join(draft, "database.dump"), dump, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(dump)
	digest := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	m := backupManifest{Platform: backupFormat, Point: "release", Generation: "g", Completed: now,
		BackupSnapshot: persistence.BackupSnapshot{Database: "original", Schema: "public", At: now, IndexSHA256: digest, Versions: []persistence.BackupVersion{}},
		Dump:           fileDigest{SizeBytes: int64(len(dump)), SHA256: digest},
	}
	hash, err := writeManifest(draft, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyPoint(t.Context(), draft, hash, m.Point); err != nil {
		t.Fatalf("private verification failed: %v", err)
	}
	link := filepath.Join(parent, m.Point)
	if err := os.Symlink(draft, link); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(link); err != nil {
			t.Error(err)
		}
	})
	if err := backupCommand(t.Context(), "state", "", link, hash); err == nil {
		t.Error("verified an unpublished backup through an alias")
	}
	for _, mode := range []bool{false, true} {
		s := config.DatabaseSettings{URL: "invalid", Generation: "g", ReadOnly: !mode, ScenarioTest: mode, ReadOnlyArtifactRoot: link, RestoredManifestSHA256: hash}
		_, db, err := configureService(t.Context(), s, false)
		if db != nil {
			db.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "unpublished") {
			t.Errorf("scenario=%v: expected rejection before opening DB, got %v", mode, err)
		}
	}
	// A published point may be mounted under another name in the isolated copy.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	published := filepath.Join(parent, "mounted")
	if err := os.Rename(draft, published); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(published, link); err != nil {
		t.Fatal(err)
	}
	if err := backupCommand(t.Context(), "state", "", link, hash); err != nil {
		t.Fatal(err)
	}
}
