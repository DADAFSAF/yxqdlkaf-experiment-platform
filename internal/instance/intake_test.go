package instance

import (
	"errors"
	"os"
	"reflect"
	"testing"
)

func TestIntakeRequiresExplicitDeploymentDecision(t *testing.T) {
	s := IntakeStore{Root: t.TempDir(), Generation: "one"}
	blocked := func() {
		t.Helper()
		if paused, err := s.Paused(); !paused || err == nil {
			t.Fatalf("unverified decision: paused=%v err=%v", paused, err)
		}
		if _, err := s.Update("open"); err == nil {
			t.Fatal("opened invalid state")
		}
	}
	blocked()
	if _, err := os.Stat(s.path()); !os.IsNotExist(err) {
		t.Fatal("automatic initialization")
	}
	check := func(action, want string) {
		t.Helper()
		state, err := s.Update(action)
		if err != nil || state.Intake != want || state.Generation != "one" || state.Mode != "normal" {
			t.Fatal(state, err)
		}
		reopened := IntakeStore{Root: s.Root, Generation: s.Generation}
		saved, err := reopened.Read()
		if err != nil || !reflect.DeepEqual(saved, state) {
			t.Fatal(saved, err)
		}
	}
	check("init", "paused")
	check("open", "open")
	if _, err := s.Update("init"); err == nil {
		t.Fatal("overwrote deployment")
	}
	s.Generation = "other"
	blocked()
	s.Generation = "one"
	check("pause", "paused")
	for _, body := range []string{"{", `{"submission_generation":"one","mode":"normal","intake":"paused","intake":"open"}`, `{"submission_generation":"one","mode":"restoring","intake":"open","restore_id":"r"}`} {
		if err := os.WriteFile(s.path(), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		blocked()
	}
	if err := s.publish(IntakeState{Generation: "one", Mode: "restoring", RestoreID: "r", Intake: "paused"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update("open"); err == nil {
		t.Fatal("unfinished restore opened intake")
	}
}

func TestLockPausedPinsDeploymentDecision(t *testing.T) {
	s := IntakeStore{Root: t.TempDir(), Generation: "one"}
	controller, err := TryLock(s.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	reject := func() {
		t.Helper()
		lock, err := s.LockPaused()
		if lock != nil {
			lock.Close()
		}
		if err == nil {
			t.Fatal("maintenance admitted without a confirmed pause")
		}
	}
	reject()
	if _, err := s.Update("init"); err != nil {
		t.Fatal(err)
	}
	s.Generation = "stale"
	reject()
	s.Generation = "one"
	lock, err := s.LockPaused()
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"open", "pause"} {
		if _, err := s.Update(action); !errors.Is(err, ErrAlreadyHeld) {
			t.Errorf("concurrent %s: %v", action, err)
		}
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update("open"); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.WriteFile(s.path(), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestVerifyPausedHoldsDecisionThroughCheck(t *testing.T) {
	s := IntakeStore{Root: t.TempDir(), Generation: "candidate"}
	initial, err := s.Update("init")
	if err != nil {
		t.Fatal(err)
	}
	controller, err := TryLock(s.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	failed := errors.New("wrong listener")
	if _, err := s.VerifyPaused(true, func() error {
		if _, err := s.Update("open"); !errors.Is(err, ErrAlreadyHeld) {
			t.Fatal("concurrent open not excluded", err)
		}
		if paused, err := s.Paused(); err != nil || !paused {
			t.Fatal("controller cannot observe pause", err)
		}
		return failed
	}); !errors.Is(err, failed) {
		t.Fatal("failure not propagated", err)
	}
	if _, err := s.VerifyPaused(true, nil); err == nil {
		t.Fatal("nil verifier accepted")
	}
	pass := func() error { return nil }
	got, err := s.VerifyPaused(false, pass)
	if err != nil || !reflect.DeepEqual(got, initial) {
		t.Fatal("check changed pause", got, err)
	}
	got, err = s.VerifyPaused(true, pass)
	if err != nil || got.Intake != "open" {
		t.Fatal("verified open failed", got, err)
	}
	if _, err := s.VerifyPaused(true, func() error { t.Fatal("checked without pause"); return nil }); err == nil {
		t.Fatal("unpaused verification")
	}
}

func TestFirstStartCannotOverridePause(t *testing.T) {
	s := IntakeStore{Root: t.TempDir(), Generation: "first"}
	calls := 0
	claim := func() error { calls++; return nil }
	if err := s.StartDeployment(false, claim); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update("pause"); err != nil {
		t.Fatal(err)
	}
	if err := s.StartDeployment(true, claim); err != nil {
		t.Fatal(err)
	}
	state, err := s.Read()
	if err != nil || calls != 1 || state.AwaitingExecutor || state.Intake != "paused" {
		t.Fatal(state, err, calls)
	}
	if err := os.WriteFile(s.path(), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.StartDeployment(true, claim); err == nil || calls != 1 {
		t.Fatal("damaged decision was replaced")
	}
}
