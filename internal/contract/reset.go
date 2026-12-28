package contract

import "time"

// ResetRoute pins the two implementation versions for an independent reset.
// Registration alone does not authorize dispatch.
type ResetRoute struct {
	Enabled               bool   `json:"enabled,omitempty"`
	VerifierOrigin        string `json:"verifier_origin,omitempty"`
	CredentialEnv         string `json:"credential_env,omitempty"`
	VerifierCredentialEnv string `json:"verifier_credential_env,omitempty"`
	Origin                string `json:"origin,omitempty"`
	Provider              Ref    `json:"provider"`
	Executor              Ref    `json:"executor"`
}

// ResetClearance is the result of a trusted site check. The referenced
// attestation covers exclusive use, storage separation and no late writers.
type ResetClearance struct {
	Proof         Ref       `json:"proof"`
	RunID         string    `json:"run_id"`
	PlanDigest    string    `json:"plan_digest"`
	BindingSHA256 string    `json:"binding_sha256"`
	CheckedAt     time.Time `json:"checked_at"`
	ValidUntil    time.Time `json:"valid_until"`
}

// ResetBaseline pins the expected root filesystem and the deployment
// directory's mount class. The approval owns this private projection.
type ResetBaseline struct {
	RootUUID    string `json:"root_uuid"`
	MountStatus string `json:"mount_status"`
}
