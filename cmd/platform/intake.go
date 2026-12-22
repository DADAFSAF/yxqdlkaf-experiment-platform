package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func manageIntake(root, action, restoreFile string) error {
	settings, err := config.Database()
	if err != nil {
		return err
	}
	if settings.Isolated() || settings.URL == "" {
		return errors.New("intake actions require a writable deployment")
	}
	store := instance.IntakeStore{Root: root, Generation: settings.Generation}
	isRestore := action == "begin-restore" || action == "review-restore" || action == "finish-restore"
	if isRestore != (restoreFile != "") {
		return errors.New("only restore actions require --restore-file")
	}
	if action == "init" || action == "begin-restore" || action == "finish-restore" {
		lock, err := instance.TryLock(root)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	var state instance.IntakeState
	if isRestore {
		record, errRead := readRestoreFile(restoreFile)
		if errRead != nil {
			return errRead
		}
		state, err = store.Restore(action, record, func() error { return verifyRestoredRuns(settings.URL) })
	} else if action == "status" {
		state, err = store.Read()
	} else {
		state, err = store.Update(action)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(state)
}

func deploymentReadiness(db *sql.DB, read func() (runtime.IntakeStatus, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "not_ready", "code": "persistence_unavailable"})
			return
		}
		state, err := read()
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "not_ready", "code": "intake_state_unconfirmed"})
			return
		}
		_ = json.NewEncoder(w).Encode(struct {
			Status string               `json:"status"`
			Intake runtime.IntakeStatus `json:"intake"`
		}{"ready", state})
	}
}

func readRestoreFile(path string) (instance.RestoreRecord, error) {
	var record instance.RestoreRecord
	file, err := os.Open(path)
	if err != nil {
		return record, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return record, errors.New("invalid restore evidence file")
	}
	dec := json.NewDecoder(io.LimitReader(file, 1<<20+1))
	dec.DisallowUnknownFields()
	if dec.Decode(&record) != nil || dec.Decode(new(any)) != io.EOF {
		return record, errors.New("invalid restore evidence JSON")
	}
	return record, nil
}

func verifyRestoredRuns(dsn string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return errors.New("invalid restored database settings")
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	if err := persistence.CheckDeployment(ctx, db); err != nil {
		return errors.New("restored database schema unconfirmed")
	}
	pending, err := (persistence.Runs{DB: db}).RecoverySnapshot(ctx)
	if err != nil || len(pending) != 0 {
		return errors.New("restored database has unresolved or unreadable Runs")
	}
	return nil
}

func restoredReadiness(db *sql.DB, point, mode string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "not_ready", "code": "persistence_unavailable"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "isolated_ready", "mode": mode, "point_id": point, "accepting_runs": false})
	}
}
