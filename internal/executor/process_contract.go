package executor

import (
	"context"
	"errors"
	"io"
)

// ProcessSpec is a Provider-prepared native executable and its declared limits.
// Executable must be a self-contained binary or have deployment-controlled dependencies.
type ProcessSpec struct {
	ExpectedVersion string
	// Metrics optionally consumes structured stdout instead of storing it as logs.
	// The writer must be bounded and must never wait for its consumer. Executor
	// closes it after the launched process exits and its stdout has drained.
	Metrics            io.WriteCloser
	StopFile           string // Optional private request file for cooperative shutdown.
	ReadinessOutput    string
	InputFiles         []InputFile
	SupportFiles       map[string][]byte
	OutputFiles        []string
	Executable         string
	SHA256             string
	Arguments          []string
	Environment        []string
	MaxExecutableBytes int64
	MaxLogBytes        int
}

// ProcessRef identifies an original local operation without relying on a PID.
type ProcessRef struct {
	RunID       string
	AttemptID   string
	OperationID string
	Handle      string
}

// ProcessSnapshot reports process and containment facts independently.
type ProcessSnapshot struct {
	OutputPresent   bool
	Ref             ProcessRef
	Exited          bool
	Reaped          bool
	ExitCode        int
	ExitCodeUnknown bool
	ExitError       error
	CleanupError    error
}

// ErrProcessUnverified indicates that the current executor cannot prove the original process identity.
var ErrProcessUnverified = errors.New("local process identity unavailable")

// InputFile stages trusted, immutable input bytes inside an isolated workspace.
// Open must check the persisted original consumer and verify the source body.
type InputFile struct {
	Name     string
	MaxBytes int64
	Open     func(context.Context) (io.ReadCloser, error)
}
