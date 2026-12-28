// Package retrospective renders immutable reviews of published report versions.
package retrospective

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

var (
	ErrInvalid   = errors.New("invalid retrospective")
	ErrConflict  = errors.New("retrospective base version changed")
	ErrReference = errors.New("report reference is not published for the specified Run")
)

type Reference struct {
	RunID    string `json:"run_id"`
	ReportID string `json:"report_id"`
	Version  string `json:"report_version"`
}

type Notes struct {
	Title           string `json:"title"`
	Facts           string `json:"facts"`
	Hypothesis      string `json:"hypothesis,omitempty"`
	Counterexamples string `json:"counterexamples,omitempty"`
	Improvements    string `json:"improvements,omitempty"`
	FollowUp        string `json:"follow_up,omitempty"`
}

// VersionConflict identifies the latest live revision at the time of the check.
type VersionConflict struct{ Current string }

func (e *VersionConflict) Error() string { return ErrConflict.Error() }
func (e *VersionConflict) Unwrap() error { return ErrConflict }

type Draft struct {
	ID      string      `json:"retrospective_id,omitempty"`
	Base    string      `json:"base_version,omitempty"`
	Source  string      `json:"source"`
	Notes   Notes       `json:"notes"`
	Reports []Reference `json:"reports"`
}

type Revision struct {
	Draft
	Version   string    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Deleted   bool      `json:"deleted,omitempty"`
}

type Report struct {
	Reference
	EvaluationID string
	Rule         string
	Result       evaluation.Result
}

// NextVersion validates the requested predecessor. The storage transaction
// checks its existence and can only insert one successor per predecessor.
func (d Draft) NextVersion() (string, error) {
	if (d.Source != "human" && d.Source != "agent") || strings.TrimSpace(d.Notes.Title) == "" ||
		strings.TrimSpace(d.Notes.Facts) == "" || len(d.Reports) == 0 || len(d.Reports) > 64 {
		return "", ErrInvalid
	}
	seen := map[Reference]bool{}
	for _, ref := range d.Reports {
		if ref.RunID == "" || ref.ReportID == "" || ref.Version == "" || seen[ref] {
			return "", ErrReference
		}
		seen[ref] = true
	}
	if d.ID == "" && d.Base == "" {
		return "v1", nil
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(d.Base, "v"), 10, 32)
	if d.ID == "" || err != nil || n == 0 || d.Base != "v"+strconv.FormatUint(n, 10) {
		return "", ErrInvalid
	}
	return "v" + strconv.FormatUint(n+1, 10), nil
}
