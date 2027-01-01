package instance

import (
	"errors"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

const maxIntakeBytes = 1 << 20

// RestoreScope identifies a single immutable recovery window outside the restored database.
type RestoreScope struct {
	ID         string    `json:"restore_id"`
	Point      string    `json:"point_id"`
	Previous   string    `json:"previous_generation"`
	Generation string    `json:"submission_generation"`
	From       time.Time `json:"from"`
	Until      time.Time `json:"until"`
}

// RestoreOperation records an external effect even when its Run is absent from the backup.
type RestoreOperation struct {
	ID       string `json:"operation_id"`
	Target   string `json:"target"`
	Result   string `json:"result"`
	Evidence string `json:"evidence"`
}

// RestoreRecord keeps the operator's evidence separate from local Run records.
type RestoreRecord struct {
	RestoreScope
	Operations          []RestoreOperation `json:"operations"`
	WindowEvidence      string             `json:"window_evidence"`
	LateEffectsExcluded bool               `json:"late_effects_excluded"`
}

// ValidPointID excludes unpublished staging names and filesystem paths.
func ValidPointID(id string) bool {
	return id != "" && strings.TrimSpace(id) == id && utf8.ValidString(id) &&
		!strings.ContainsAny(id, ":\x00\r\n/\\") && filepath.IsLocal(id) && id != "." && !strings.HasPrefix(id, ".partial-")
}

func (r RestoreRecord) valid(complete bool) bool {
	if strings.TrimSpace(r.ID) == "" || !ValidPointID(r.Point) ||
		!common.ValidDeploymentGeneration(r.Previous) || !common.ValidDeploymentGeneration(r.Generation) || r.Previous == r.Generation ||
		r.From.IsZero() || r.Until.Before(r.From) || r.Operations == nil {
		return false
	}
	if complete && (!r.LateEffectsExcluded || strings.TrimSpace(r.WindowEvidence) == "") {
		return false
	}
	return r.validOperations(complete)
}

func (r RestoreRecord) validOperations(complete bool) bool {
	seen := map[string]bool{}
	for _, op := range r.Operations {
		if strings.TrimSpace(op.ID) == "" || strings.TrimSpace(op.Target) == "" || seen[op.ID] {
			return false
		}
		seen[op.ID] = true
		switch op.Result {
		case "pending":
			if complete || r.LateEffectsExcluded {
				return false
			}
		case "released", "not_dispatched":
			if strings.TrimSpace(op.Evidence) == "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (s IntakeState) validRestores() bool {
	if len(s.Restores) == 0 {
		return s.Mode == "normal" && s.RestoreID == ""
	}
	if s.Mode == "restoring" && s.Intake != "paused" {
		return false
	}
	seen := map[string]bool{}
	generation := s.Restores[0].Previous
	used := map[string]bool{generation: true}
	for i, r := range s.Restores {
		if !r.valid(i < len(s.Restores)-1 || s.Mode == "normal") || seen[r.ID] || used[r.Generation] || r.Previous != generation {
			return false
		}
		seen[r.ID], used[r.Generation] = true, true
		generation = r.Generation
	}
	return s.Generation == generation && s.RestoreID == s.Restores[len(s.Restores)-1].ID
}

// Restore serializes recovery updates with pause/open. The caller holds the
// instance lock during generation changes and verifies the restored DB before finish.
func (s IntakeStore) Restore(action string, r RestoreRecord, verify func() error) (IntakeState, error) {
	r.From, r.Until = r.From.UTC(), r.Until.UTC()
	if s.Root == "" || !r.valid(false) || r.Generation != s.Generation || r.Until.After(time.Now()) {
		return IntakeState{}, errors.New("invalid recovery scope or generation")
	}
	lock, err := TryLock(filepath.Dir(s.path()))
	if err != nil {
		return IntakeState{}, err
	}
	defer lock.Close()
	state, err := s.Read()
	if errors.Is(err, ErrGenerationMismatch) && action == "begin-restore" {
		previous := IntakeStore{Root: s.Root, Generation: r.Previous}
		state, err = previous.Read()
	}
	if err != nil {
		return IntakeState{}, err
	}
	if action == "begin-restore" {
		return s.beginRestore(state, r)
	}
	return s.advanceRestore(state, r, action, verify)
}

func (s IntakeStore) beginRestore(state IntakeState, r RestoreRecord) (IntakeState, error) {

	if state.RestoreID == r.ID && state.Restores[len(state.Restores)-1].RestoreScope == r.RestoreScope {
		return state, nil // A lost reply must not reset progress, even after completion.
	}
	if !usableHeaderPrefix(r.Generation) {
		return IntakeState{}, errGenerationHeader
	}
	if state.Intake != "paused" || state.Mode != "normal" || state.Generation != r.Previous {
		return IntakeState{}, errors.New("restore requires the paused previous deployment")
	}
	state.AwaitingExecutor = false
	state.Mode, state.RestoreID, state.Generation = "restoring", r.ID, r.Generation
	state.Restores = append(state.Restores, r)
	if !state.validRestores() {
		return IntakeState{}, errors.New("restore identity or generation reused")
	}
	return s.commit(state)
}

func (s IntakeStore) advanceRestore(state IntakeState, r RestoreRecord, action string, verify func() error) (IntakeState, error) {
	if state.RestoreID != r.ID {
		return IntakeState{}, errors.New("restore identifier mismatch")
	}
	last := &state.Restores[len(state.Restores)-1]
	if last.RestoreScope != r.RestoreScope {
		return IntakeState{}, errors.New("restore scope changed")
	}
	switch action {
	case "review-restore":
		if state.Mode != "restoring" || !preservesOperations(last.Operations, r.Operations) {
			return IntakeState{}, errors.New("review must preserve known operations and targets")
		}
		*last = r
	case "finish-restore":
		return s.finishRestore(state, r, *last, verify)
	default:
		return IntakeState{}, errors.New("invalid restore action")
	}
	return s.commit(state)
}

func (s IntakeStore) finishRestore(state IntakeState, r, last RestoreRecord, verify func() error) (IntakeState, error) {

	if !r.valid(true) || !reflect.DeepEqual(last, r) {
		return IntakeState{}, errors.New("saved recovery evidence incomplete or changed")
	}
	if state.Mode == "normal" {
		return state, nil
	}
	if verify == nil {
		return IntakeState{}, errors.New("missing restored database check")
	}
	if err := s.verifyUnchanged(state, verify); err != nil {
		return IntakeState{}, err
	}
	state.Mode = "normal" // Only a separate open command can admit new Runs.
	return s.commit(state)
}

func preservesOperations(previous, next []RestoreOperation) bool {
	targets := map[string]string{}
	for _, op := range next {
		targets[op.ID] = op.Target
	}
	for _, op := range previous {
		if targets[op.ID] != op.Target {
			return false
		}
	}
	return true
}
