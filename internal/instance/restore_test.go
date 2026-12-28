package instance

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestRestoreResumesWithoutRotatingOrDroppingOperations(t *testing.T) {
	old := IntakeStore{Root: t.TempDir(), Generation: "g0"}
	next := IntakeStore{Root: old.Root, Generation: "g1"}
	update := func(s IntakeStore, action string) {
		t.Helper()
		if _, err := s.Update(action); err != nil {
			t.Fatal(err)
		}
	}
	update(old, "init")
	update(old, "open")
	base := RestoreRecord{RestoreScope: RestoreScope{ID: "restore-1", Point: "p1", Previous: "g0", Generation: "g1", From: time.Unix(10, 0), Until: time.Unix(20, 0)}, Operations: []RestoreOperation{}}
	if _, err := next.Restore("begin-restore", base, nil); err == nil {
		t.Fatal("restored over open deployment")
	}
	update(old, "pause")
	for _, point := range []string{".partial-123", "../old", ".", "..", " p1 ", "p/q", `p\q`} {
		bad := base
		bad.Point = point
		if _, err := next.Restore("begin-restore", bad, nil); err == nil {
			t.Fatalf("began restore with unpublished or invalid point %q", point)
		}
	}
	if _, err := next.Restore("begin-restore", base, nil); err != nil {
		t.Fatal(err)
	}
	if lock, err := next.LockPaused(); err == nil {
		lock.Close()
		t.Fatal("restoring deployment allowed ordinary maintenance")
	}
	if _, err := old.Update("open"); err == nil {
		t.Fatal("old generation reopened")
	}
	review := base
	review.Operations = []RestoreOperation{{ID: "missing-in-backup", Target: "host", Result: "pending"}}
	saved, err := next.Restore("review-restore", review, nil)
	if err != nil {
		t.Fatal(err)
	}
	restarted := IntakeStore{Root: old.Root, Generation: "g1"}
	retry, err := restarted.Restore("begin-restore", base, nil)
	if err != nil || !reflect.DeepEqual(retry, saved) {
		t.Fatalf("lost progress: %+v %v", retry, err)
	}
	if _, err := restarted.Restore("review-restore", base, nil); err == nil {
		t.Fatal("operation removed")
	}
	wrong := base
	wrong.Point = "other"
	if _, err := restarted.Restore("begin-restore", wrong, nil); err == nil {
		t.Fatal("changed restore point")
	}
	wrong = base
	wrong.Previous = "g1"
	wrong.Generation = "g2"
	later := IntakeStore{Root: old.Root, Generation: "g2"}
	if _, err := later.Restore("begin-restore", wrong, nil); err == nil {
		t.Fatal("rotated twice")
	}
	if _, err := next.Restore("finish-restore", review, func() error { return nil }); err == nil {
		t.Fatal("finished with pending operation")
	}
	review.WindowEvidence = "infra/window"
	review.LateEffectsExcluded = true
	review.Operations[0].Result = "released"
	review.Operations[0].Evidence = "infra/receipt"
	if _, err := next.Restore("finish-restore", review, func() error { return nil }); err == nil {
		t.Fatal("used unsaved evidence")
	}
	if _, err := next.Restore("review-restore", review, nil); err != nil {
		t.Fatal(err)
	}
	blocked := errors.New("pending run")
	if _, err := next.Restore("finish-restore", review, func() error { return blocked }); !errors.Is(err, blocked) {
		t.Fatal(err)
	}
	if _, err := next.Update("open"); err == nil {
		t.Fatal("opened during restore")
	}
	final, err := next.Restore("finish-restore", review, func() error { return nil })
	if err != nil || final.Intake != "paused" || final.Mode != "normal" {
		t.Fatal(final, err)
	}
	if _, err := next.Restore("finish-restore", review, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := later.Restore("begin-restore", wrong, nil); err == nil {
		t.Fatal("reused recovery ID")
	}
	wrong.ID = "restore-2"
	if _, err := later.Restore("begin-restore", wrong, nil); err != nil {
		t.Fatal(err)
	}
	if state, err := later.Read(); err != nil || len(state.Restores) != 2 || state.Restores[0].Operations[0].Result != "released" {
		t.Fatal(state, err)
	}
}
