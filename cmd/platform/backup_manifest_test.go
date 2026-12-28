package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
)

func TestBackupManifestVerification(t *testing.T) {
	hash := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	dir := t.TempDir()
	dump := []byte("test dump")
	if err := os.WriteFile(filepath.Join(dir, "database.dump"), dump, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "objects"), 0700); err != nil {
		t.Fatal(err)
	}
	m := backupManifest{Platform: backupFormat, Point: "valid", Generation: "g", Completed: time.Now().UTC(),
		Dump: fileDigest{SizeBytes: int64(len(dump)), SHA256: hash(dump)}}
	m.Database, m.Schema, m.IndexSHA256, m.At = "source", "app", hash(nil), m.Completed
	v := persistence.BackupVersion{File: contract.Ref{ID: "file", Version: "1"}, Key: strings.Repeat("a", 32),
		SHA256: hash(nil), Availability: "expired", Omitted: "expired"}
	m.Versions = []persistence.BackupVersion{v}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(body)
	entry, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, from, to string }{
		{"consistent", raw, raw},
		{"duplicate", `"database":`, `"database":"other","database":`},
		{"nested", `"omitted":`, `"omitted":"past_retention","OMITTED":`},
		{"null", `"retained":false`, `"retained":null`},
		{"missing_index", m.IndexSHA256, "invalid"},
		{"missing_size", `"size_bytes":0,`, ""},
		{"missing_retention", `"retained":false,`, ""},
		{"omission_without_retention", `"availability":"expired","retained":false,"omitted":"expired"`, `"availability":"available","omitted":"past_retention"`},
		{"reversed_time", `"completed_at":"` + m.Completed.Format(time.RFC3339Nano), `"completed_at":"` + m.At.Add(-time.Second).Format(time.RFC3339Nano)},
		{"duplicate_file", string(entry), string(entry) + "," + string(entry)},
		{"unknown_skip", `"omitted":"expired"`, `"omitted":"skip"`},
		{"available_skipped", `"availability":"expired"`, `"availability":"available"`},
		{"retained_skipped", `"retained":false,"omitted":"expired"`, `"retained":true,"omitted":"past_retention"`},
		{"partial", `"valid"`, `".partial-xyz"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := []byte(strings.Replace(raw, tc.from, tc.to, 1))
			if string(b) == raw && tc.name != "consistent" {
				t.Fatal("fixture not changed")
			}
			if err := os.WriteFile(filepath.Join(dir, manifestName), b, 0600); err != nil {
				t.Fatal(err)
			}
			point := m.Point
			if tc.name == "partial" {
				point = ".partial-xyz"
			}
			// The checksum is deliberately correct for each variant.
			_, err := verifyPoint(t.Context(), dir, hash(b), point)
			if (err == nil) != (tc.name == "consistent") {
				t.Fatalf("unexpected verification result: %v", err)
			}
		})
	}
}
