package instance

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"unicode/utf8"
)

// ErrGenerationMismatch prevents a stale controller from taking over a restored database.
var ErrGenerationMismatch = errors.New("deployment generation mismatch")

// IntakeState is the deployment-owned decision outside the business database.
type IntakeState struct {
	AwaitingExecutor bool            `json:"awaiting_executor,omitempty"`
	Generation       string          `json:"submission_generation"`
	Mode             string          `json:"mode"`
	Intake           string          `json:"intake"`
	RestoreID        string          `json:"restore_id,omitempty"`
	Restores         []RestoreRecord `json:"restores,omitempty"`
}

// IntakeStore binds a controller to one deployment generation.
type IntakeStore struct {
	Root       string
	Generation string
}

func (s IntakeStore) path() string { return filepath.Join(s.Root, "deployment", "intake.json") }

func validGeneration(g string) bool {
	return g != "" && len(g) <= 254 && utf8.ValidString(g) && strings.TrimSpace(g) == g && !strings.ContainsAny(g, ":\x00\r\n")
}

// Older deployments accepted commas and control bytes. Keep those records
// readable for handoff, but never issue a new Idempotency-Key with that prefix.
// validGeneration already reserves a colon and at least one suffix byte.
func usableHeaderPrefix(g string) bool {
	return !strings.ContainsFunc(g, func(r rune) bool {
		return r == ',' || r == 0x7f || (r < ' ' && r != '\t')
	})
}

var errGenerationHeader = errors.New("deployment generation cannot prefix an Idempotency-Key")

// Read verifies the whole published record. Missing or invalid state never means open.
func (s IntakeStore) Read() (IntakeState, error) {
	var state IntakeState
	if s.Root == "" || !validGeneration(s.Generation) {
		return state, errors.New("invalid intake deployment identity")
	}
	info, err := os.Lstat(s.path())
	if err != nil {
		return state, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxIntakeBytes {
		return state, errors.New("invalid intake state file")
	}
	file, err := os.Open(s.path())
	if err != nil {
		return state, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxIntakeBytes+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return state, err
	}
	return s.decodeState(data)
}

func (s IntakeStore) decodeState(data []byte) (IntakeState, error) {
	var state IntakeState
	if err := json.Unmarshal(data, &state); err != nil {
		return IntakeState{}, errors.New("malformed intake state")
	}
	canonical, err := json.Marshal(state)
	if err != nil || !bytes.Equal(bytes.TrimSpace(data), canonical) ||
		(state.Intake != "paused" && state.Intake != "open") ||
		(state.Mode != "normal" && state.Mode != "restoring") ||
		(state.AwaitingExecutor && (state.Intake != "paused" || state.Mode != "normal" || len(state.Restores) != 0)) ||
		!state.validRestores() {
		return IntakeState{}, errors.New("invalid intake state")
	}
	if state.Generation != s.Generation {
		return IntakeState{}, ErrGenerationMismatch
	}
	return state, nil
}

// Paused returns a fail-closed decision for the Runtime's last admission check.
func (s IntakeStore) Paused() (bool, error) {
	state, err := s.Read()
	if err == nil && state.Intake == "open" && !usableHeaderPrefix(state.Generation) {
		return true, errGenerationHeader
	}
	return err != nil || state.Intake != "open", err
}

// LockPaused pins the deployment decision for a stopped maintenance command.
// The caller must already hold the instance lock and close the returned
// lock before releasing the instance. Never wait behind an intake transition.
func (s IntakeStore) LockPaused() (*Lock, error) {
	lock, _, err := s.lockPausedDecision()
	return lock, err
}

// VerifyPaused holds only the deployment decision lock. The running controller
// owns the instance lock and must still be able to read the paused state.
func (s IntakeStore) VerifyPaused(open bool, verify func() error) (IntakeState, error) {
	if verify == nil {
		return IntakeState{}, errors.New("release verification is required")
	}
	lock, state, err := s.lockPausedDecision()
	if err != nil {
		return IntakeState{}, err
	}
	defer lock.Close()
	if open && !usableHeaderPrefix(state.Generation) {
		return IntakeState{}, errGenerationHeader
	}
	if err := s.verifyUnchanged(state, verify); err != nil {
		return IntakeState{}, err
	}
	if !open {
		return state, nil
	}
	state.AwaitingExecutor = false
	state.Intake = "open"
	return s.commit(state)
}

// verifyUnchanged runs under the deployment decision lock. The lock excludes
// cooperating writers, but the state volume can disappear or be restored while
// waiting for the listener or database. Never republish a stale snapshot.
func (s IntakeStore) verifyUnchanged(expected IntakeState, verify func() error) error {
	if err := verify(); err != nil {
		return err
	}
	current, err := s.Read()
	if err != nil {
		return fmt.Errorf("recheck deployment after verification: %w", err)
	}
	if !reflect.DeepEqual(current, expected) {
		return errors.New("deployment changed during verification")
	}
	return nil
}

func (s IntakeStore) lockPausedDecision() (*Lock, IntakeState, error) {
	if s.Root == "" || !validGeneration(s.Generation) {
		return nil, IntakeState{}, errors.New("invalid intake deployment identity")
	}
	decision, err := TryLock(filepath.Dir(s.path()))
	if err != nil {
		return nil, IntakeState{}, err
	}
	state, err := s.Read()
	if err != nil || state.Mode != "normal" || state.Intake != "paused" {
		return nil, IntakeState{}, errors.Join(errors.New("maintenance requires confirmed normal paused state"), err, decision.Close())
	}
	return decision, state, nil
}

// Update serializes deployment writers. A persisted pause still needs live
// confirmation from the controller before handing over an in-flight admission.
func (s IntakeStore) Update(action string) (IntakeState, error) {
	if s.Root == "" || !validGeneration(s.Generation) {
		return IntakeState{}, errors.New("invalid intake deployment identity")
	}
	if (action == "init" || action == "open") && !usableHeaderPrefix(s.Generation) {
		return IntakeState{}, errGenerationHeader
	}
	dir := filepath.Dir(s.path())
	lock, err := TryLock(dir)
	if err != nil {
		return IntakeState{}, err
	}
	defer lock.Close()
	return s.updateLocked(action)
}

func (s IntakeStore) updateLocked(action string) (IntakeState, error) {
	state, err := s.Read()
	switch action {
	case "init":
		if !errors.Is(err, os.ErrNotExist) {
			return IntakeState{}, errors.New("intake initialization requires absent state")
		}
		state = IntakeState{Generation: s.Generation, Mode: "normal", Intake: "paused"}
	case "pause", "open":
		if err != nil {
			return IntakeState{}, err
		}
		if action == "open" && state.Mode != "normal" {
			return IntakeState{}, errors.New("deployment recovery is incomplete")
		}
		state.AwaitingExecutor = false
		state.Intake = "paused"
		if action == "open" {
			state.Intake = "open"
		}
	default:
		return IntakeState{}, errors.New("invalid intake action")
	}
	return s.commit(state)
}

func (s IntakeStore) commit(state IntakeState) (IntakeState, error) {
	if err := s.publish(state); err != nil {
		return IntakeState{}, fmt.Errorf("publish intake state, verify with status: %w", err)
	}
	saved, err := s.Read()
	if err != nil || !reflect.DeepEqual(saved, state) {
		return IntakeState{}, errors.New("published intake state unconfirmed")
	}
	return saved, nil
}

func (s IntakeStore) publish(state IntakeState) error {
	body, err := json.Marshal(state)
	if err != nil || len(body) > maxIntakeBytes {
		return errors.New("invalid or oversized deployment record")
	}
	dir := filepath.Dir(s.path())
	file, err := os.CreateTemp(dir, ".intake-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(body)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), s.path()); err != nil {
		return err
	}
	return syncIntakeDirectory(dir)
}

func syncIntakeDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// StartDeployment is called under the service instance lock. A lost local file
// alone cannot authorize admission. An explicit pause cancels deferred opening.
func (s IntakeStore) StartDeployment(executable bool, claim func() error) error {
	if s.Root == "" || !validGeneration(s.Generation) || !usableHeaderPrefix(s.Generation) {
		return errors.New("invalid deployment identity")
	}
	lock, err := TryLock(filepath.Dir(s.path()))
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := s.Read()
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := claim(); err != nil {
			return err
		}
		state = IntakeState{Generation: s.Generation, Mode: "normal", Intake: "paused", AwaitingExecutor: true}
	case err != nil:
		return err
	case !state.AwaitingExecutor || !executable:
		return nil
	}
	if executable {
		state.Intake, state.AwaitingExecutor = "open", false
	}
	_, err = s.commit(state)
	return err
}
