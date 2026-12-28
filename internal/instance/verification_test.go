package instance

import (
	"errors"
	"os"
	"reflect"
	"testing"
	"time"
)

// A deployment lock excludes other deployment commands, but cannot prevent
// loss or replacement of the underlying record while waiting for a listener.
func TestVerifyPausedRechecksDecision(t *testing.T) {
	for _, tc := range []struct {
		name string
		open bool
	}{
		{"verify_missing", false}, {"open_missing", true}, {"open_corrupt", true}, {"generation_changed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := IntakeStore{Root: t.TempDir(), Generation: "one"}
			state, err := store.Update("init")
			if err != nil {
				t.Fatal(err)
			}
			ran := false
			_, err = store.VerifyPaused(tc.open, func() error {
				ran = true
				switch tc.name {
				case "open_corrupt":
					if err := os.WriteFile(store.path(), []byte("{"), 0600); err != nil {
						t.Fatal(err)
					}
				case "generation_changed":
					state.Generation = "two"
					if err := store.publish(state); err != nil {
						t.Fatal(err)
					}
				default:
					if err := os.Remove(store.path()); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			})
			if !ran || err == nil {
				t.Fatal("verified a stale deployment decision")
			}
			if paused, err := store.Paused(); !paused || err == nil {
				t.Fatal("recreated or opened an unconfirmed deployment")
			}
			if tc.name == "generation_changed" {
				other := IntakeStore{Root: store.Root, Generation: "two"}
				if got, err := other.Read(); err != nil || !reflect.DeepEqual(got, state) {
					t.Fatal("overwrote replacement", got, err)
				}
			} else if tc.name != "open_corrupt" {
				if _, err := os.Stat(store.path()); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("expected missing decision", err)
				}
			}
		})
	}
}

func TestRestoreRechecksEvidenceAfterScan(t *testing.T) {
	old := IntakeStore{Root: t.TempDir(), Generation: "old"}
	if _, err := old.Update("init"); err != nil {
		t.Fatal(err)
	}
	s := IntakeStore{Root: old.Root, Generation: "new"}
	r := RestoreRecord{RestoreScope: RestoreScope{ID: "r", Point: "p", Previous: "old", Generation: "new",
		From: time.Unix(10, 0).UTC(), Until: time.Unix(20, 0).UTC()}, Operations: []RestoreOperation{}}
	prior, err := s.Restore("begin-restore", r, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.WindowEvidence, r.LateEffectsExcluded = "reviewed", true
	reviewed, err := s.Restore("review-restore", r, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Restoring the state volume during the DB check can roll the evidence
	// back without changing the generation, restore ID, mode or pause flag.
	_, err = s.Restore("finish-restore", r, func() error {
		if err := s.publish(prior); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if err == nil {
		t.Fatal("finished with evidence that is no longer on disk")
	}
	restarted := IntakeStore{Root: s.Root, Generation: s.Generation}
	if got, err := restarted.Read(); err != nil || !reflect.DeepEqual(got, prior) {
		t.Fatal("lost pending review", got, err)
	}
	if _, err := restarted.Update("open"); err == nil {
		t.Fatal("opened during recovery")
	}
	if got, err := restarted.Restore("review-restore", r, nil); err != nil || !reflect.DeepEqual(got, reviewed) {
		t.Fatal("could not review again", err)
	}
	finished, err := restarted.Restore("finish-restore", r, func() error { return nil })
	if err != nil || finished.Mode != "normal" || finished.Intake != "paused" {
		t.Fatal("could not finish after rechecking", err)
	}
}
