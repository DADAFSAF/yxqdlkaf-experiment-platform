package instance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIntakeGenerationMustFitOneHeader(t *testing.T) {
	for _, bad := range []string{"east,west", "ab\x01cd", "ab\x7fcd", "ab\xff", strings.Repeat("x", 255)} {
		t.Run("init", func(t *testing.T) {
			store := IntakeStore{Root: t.TempDir(), Generation: bad}
			if _, err := store.Update("init"); err == nil {
				t.Errorf("published generation %q", bad)
			}
			if _, err := os.Stat(store.path()); !os.IsNotExist(err) {
				t.Fatalf("unusable intake file left behind: %v", err)
			}
		})
		t.Run("restore", func(t *testing.T) {
			old := IntakeStore{Root: t.TempDir(), Generation: "old"}
			if _, err := old.Update("init"); err != nil {
				t.Fatal(err)
			}
			next := IntakeStore{Root: old.Root, Generation: bad}
			if _, err := next.Restore("begin-restore", restoreWindow(old.Generation, bad), nil); err == nil {
				t.Errorf("began recovery into generation %q", bad)
			}
			if state, err := old.Read(); err != nil || state.Intake != "paused" || state.Mode != "normal" {
				t.Fatal("previous paused record lost", err)
			}
		})
	}
	for _, valid := range []string{"部署甲", strings.Repeat("a", 254)} {
		s := IntakeStore{Root: t.TempDir(), Generation: valid}
		if _, err := s.Update("init"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.VerifyPaused(true, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
}

func restoreWindow(previous, next string) RestoreRecord {
	return RestoreRecord{RestoreScope: RestoreScope{ID: "transition", Point: "backup",
		Previous: previous, Generation: next, From: time.Unix(10, 0), Until: time.Unix(20, 0)},
		Operations: []RestoreOperation{}}
}

func TestLegacyGenerationCanPauseButNotReopen(t *testing.T) {
	store := IntakeStore{Root: t.TempDir(), Generation: "old,key"}
	if err := os.Mkdir(filepath.Dir(store.path()), 0700); err != nil {
		t.Fatal(err)
	}
	// Simulate a previous binary which allowed an unusable header prefix.
	if err := os.WriteFile(store.path(), []byte(`{"submission_generation":"old,key","mode":"normal","intake":"open"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if paused, err := store.Paused(); !paused || err == nil {
		t.Error("unusable key prefix advertised as open")
	}
	if _, err := store.Update("pause"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.VerifyPaused(true, func() error { return nil }); err == nil {
		t.Error("release command reopened an unusable generation")
	}
	if _, err := store.Update("open"); err == nil {
		t.Error("development command reopened an unusable generation")
	}
	next := IntakeStore{Root: store.Root, Generation: "new"}
	record := restoreWindow(store.Generation, next.Generation)
	if _, err := next.Restore("begin-restore", record, nil); err != nil {
		t.Fatal(err)
	}
	restarted := IntakeStore{Root: next.Root, Generation: next.Generation}
	if s, err := restarted.Restore("begin-restore", record, nil); err != nil || len(s.Restores) != 1 || s.Intake != "paused" {
		t.Fatal("lost the original transition", err)
	}
}
