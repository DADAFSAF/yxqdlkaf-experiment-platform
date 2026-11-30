package experiment

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Fixture controls and probes only the dedicated test target.
type Fixture interface {
	Probe(context.Context) (int, error)
	Enable(runID string, ttl time.Duration) error
	Disable(runID string) error
}

type job struct {
	id            string
	cancel        context.CancelFunc
	done          chan struct{}
	stopRequested bool
	persistErr    error
}

// Service owns one execution slot and its journal. Create it with Open.
type Service struct {
	mu      sync.Mutex
	dir     string
	fixture Fixture
	active  *job
	closed  bool
}

// Open takes ownership of a dedicated journal directory for a single service
// instance. The caller supplies a fresh, process-local fixture.
func Open(ctx context.Context, dir string, fixture Fixture) (*Service, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create experiment journal: %w", err)
	}
	s := &Service{dir: dir, fixture: fixture}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("list experiment journal: %w", err)
	}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !runIDValid(id) {
			continue
		}
		run, err := readRun(dir, id)
		if err != nil {
			return nil, err
		}
		if run.FinishedAt != nil && run.Cleanup != "pending" && run.Cleanup != "unverified" {
			continue
		}
		if err := s.reconcile(ctx, &run); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Service) reconcile(ctx context.Context, run *Run) error {
	if run.RuleIntent {
		evidence := s.probe(ctx, run.Parameters.ClientTimeoutMS, http.StatusOK)
		if !evidence.passed() {
			return fmt.Errorf("verify recovery of interrupted experiment %s", run.ID)
		}
		run.Recovery = &evidence
		run.Cleanup = "verified"
		run.CleanupError = ""
	} else {
		run.Cleanup = "not_needed"
	}
	if run.FinishedAt == nil {
		now := time.Now().UTC()
		run.FinishedAt = &now
		run.Status = interrupted
		run.Error = "platform restarted before the run reached a terminal state"
	}
	return saveRun(s.dir, *run)
}

// Readiness probes the configured fixture without changing any experiment state.
func (s *Service) Readiness(ctx context.Context) Evidence {
	return s.probe(ctx, 500, http.StatusOK)
}

// Start validates and journals a run before handing it to the background worker.
func (s *Service) Start(ctx context.Context, parameters Parameters) (Run, error) {
	return s.start(ctx, parameters, "")
}

func (s *Service) start(ctx context.Context, parameters Parameters, retryOf string) (Run, error) {
	if !parameters.valid() {
		return Run{}, ErrInvalid
	}
	s.mu.Lock()
	availability := s.available()
	s.mu.Unlock()
	if availability != nil {
		return Run{}, availability
	}

	if evidence := s.probe(ctx, parameters.ClientTimeoutMS, http.StatusOK); !evidence.passed() {
		return Run{}, ErrUnavailable
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Run{}, err
	}
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	var id [16]byte
	rand.Read(id[:])
	run := Run{
		ID: hex.EncodeToString(id[:]), RetryOf: retryOf, Parameters: parameters,
		Status: queued, StartedAt: time.Now().UTC(), Cleanup: "not_needed",
	}
	if err := saveRun(s.dir, run); err != nil {
		return Run{}, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	active := &job{id: run.ID, cancel: cancel, done: make(chan struct{})}
	s.active = active
	go s.execute(runCtx, active, run)
	return run, nil
}

// available is called with the service lock held.
func (s *Service) available() error {
	if s.closed {
		return ErrUnavailable
	}
	if s.active != nil {
		return ErrBusy
	}
	return nil
}

// Get reads the persisted snapshot for a run.
func (s *Service) Get(id string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readRun(s.dir, id)
}

// Stop records and requests cancellation. Repeated requests leave the result unchanged.
func (s *Service) Stop(id string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, err := readRun(s.dir, id)
	if err != nil || run.FinishedAt != nil || run.StopRequested {
		return run, err
	}
	if s.active == nil || s.active.id != id {
		return Run{}, ErrUnavailable
	}
	run.StopRequested = true
	err = saveRun(s.dir, run)
	s.active.stopRequested = true
	s.active.cancel()
	return run, err
}

// Retry starts a new run with a clean terminal run's recorded parameters.
func (s *Service) Retry(ctx context.Context, id string) (Run, error) {
	run, err := s.Get(id)
	if err != nil {
		return Run{}, err
	}
	if run.FinishedAt == nil || (run.Cleanup != "verified" && run.Cleanup != "not_needed") {
		return Run{}, ErrRetry
	}
	return s.start(ctx, run.Parameters, id)
}

// Close stops accepting runs, asks any active run to stop and waits for cleanup.
func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	active := s.active
	if active != nil {
		active.cancel()
	}
	s.mu.Unlock()
	if active == nil {
		return nil
	}
	select {
	case <-active.done:
		return active.persistErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) update(active *job, run *Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run.StopRequested = active.stopRequested
	return saveRun(s.dir, *run)
}

func (s *Service) finish(ctx context.Context, active *job, run *Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(active.done)
	run.StopRequested = active.stopRequested
	if run.Status == completed && ctx.Err() != nil {
		run.Status = cancelled
		run.Error = "stop requested before the run completed"
	}
	now := time.Now().UTC()
	run.FinishedAt = &now
	active.persistErr = saveRun(s.dir, *run)
	if active.persistErr != nil {
		slog.Error("could not persist experiment result", "experiment_id", run.ID, "error", active.persistErr)
	}
	// Hold the slot when cleanup or the terminal journal write is uncertain.
	if active.persistErr == nil && run.Cleanup != "unverified" {
		s.active = nil
	}
}
