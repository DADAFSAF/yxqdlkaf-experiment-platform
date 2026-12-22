// Package common defines stable values used across the platform's modules.
package common

import (
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// ValidIdentifier checks exact identifiers without rewriting their identity.
func ValidIdentifier(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

// MaxBudgetMS is the largest whole millisecond duration representable by Go.
const MaxBudgetMS = math.MaxInt64 / int64(time.Millisecond)

// ValidBudgetMS guards deadline arithmetic before converting milliseconds to nanoseconds.
func ValidBudgetMS(ms int64) bool { return ms > 0 && ms <= MaxBudgetMS }

// ErrorCode identifies a platform error independently of its message or HTTP status.
type ErrorCode string

const (
	CodeV3NotInitialized       ErrorCode = "v3_not_initialized"
	CodeExecutionSlotBusy      ErrorCode = "execution_slot_busy"
	CodeRunIntakePaused        ErrorCode = "run_intake_paused"
	CodeRunRecoveryInProgress  ErrorCode = "run_recovery_in_progress"
	CodePersistenceUnavailable ErrorCode = "persistence_unavailable"
)

// TimeoutStage identifies which part of an operation reached its deadline.
// Its zero value indicates that no timeout stage was reported. The stage alone
// does not establish whether a request was sent or a remote operation ended.
type TimeoutStage string

const (
	TimeoutWaitingForSlot TimeoutStage = "waiting_for_slot"
	TimeoutConnecting     TimeoutStage = "connecting"
	TimeoutAwaitingReply  TimeoutStage = "awaiting_reply"
	TimeoutExecution      TimeoutStage = "execution"
	TimeoutCleanup        TimeoutStage = "cleanup"
)
