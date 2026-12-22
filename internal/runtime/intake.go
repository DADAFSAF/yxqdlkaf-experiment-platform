package runtime

import "errors"

// IntakeStatus distinguishes the deployment decision from the local Run slot.
type IntakeStatus struct {
	Paused           bool `json:"paused"`
	PauseConfirmed   bool `json:"pause_confirmed"`
	AdmissionPending bool `json:"admission_pending"`
	RecoveryPending  bool `json:"recovery_pending"`
	Busy             bool `json:"busy"`
}

func (r *TrafficRuntime) deploymentPaused() bool {
	if r.DeploymentPaused == nil {
		return true
	}
	paused, err := r.DeploymentPaused()
	return err != nil || paused
}

// IntakeStatus observes the same critical section as final admission and
// transaction resolution. A write to deployment state alone cannot acknowledge
// a pause while an admission may still commit.
func (r *TrafficRuntime) IntakeStatus() (IntakeStatus, error) {
	if !r.mu.TryLock() {
		return IntakeStatus{}, errors.New("admission state changing")
	}
	defer r.mu.Unlock()
	if r.closed || r.Parent.Err() != nil || r.DeploymentPaused == nil {
		return IntakeStatus{}, ErrIntakePaused
	}
	paused, err := r.DeploymentPaused()
	if err != nil {
		return IntakeStatus{}, err
	}
	r.Gate.mu.Lock()
	defer r.Gate.mu.Unlock()
	return IntakeStatus{
		Paused:           paused || r.Gate.paused,
		PauseConfirmed:   paused && r.pending == nil,
		AdmissionPending: r.pending != nil,
		RecoveryPending:  !r.Gate.recovered,
		Busy:             r.Gate.slot.Load() != nil,
	}, nil
}
