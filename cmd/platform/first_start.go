package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func startIntake(parent context.Context, settings config.DatabaseSettings, db *sql.DB, submitter transport.RunSubmitter) error {
	store := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
	state, err := store.Read()
	if err == nil && !state.AwaitingExecutor {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Existing invalid state stays closed.
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := persistence.CheckRunAccess(ctx, db); err != nil {
		return err
	}
	_, executable := submitter.(*runtime.TrafficRuntime)
	err = store.StartDeployment(executable, func() error {
		return persistence.ClaimFirstStart(ctx, db, settings.Generation)
	})
	if errors.Is(err, persistence.ErrFirstStartUnavailable) {
		slog.Warn("no fresh installation record for this generation; recover the original intake state")
		return nil
	}
	return err
}

// Query-only readiness never issues an execution release proof.
func queryReadiness(settings config.DatabaseSettings, db *sql.DB) http.HandlerFunc {
	store := instance.IntakeStore{Root: settings.StateDir, Generation: settings.Generation}
	return deploymentReadiness(db, func() (runtime.IntakeStatus, error) {
		state, err := store.Read()
		if err != nil {
			return runtime.IntakeStatus{}, err
		}
		if state.Mode != "normal" || state.Intake != "paused" {
			return runtime.IntakeStatus{}, errors.New("query service requires a normal paused deployment")
		}
		return runtime.IntakeStatus{Paused: true, PauseConfirmed: true}, nil
	})
}

func (recovery startupRecovery) canStartIntake(isolated bool) bool {
	return !isolated && recovery.err == nil && len(recovery.pending) == 0
}
