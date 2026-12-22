package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
)

const ExactSequenceV1 = "exact-sequence-v1"
const RequiredRecordsV1 = "required-records-v1"

// RecordAssertion is frozen with the original profile, never sent to the task.
type RecordAssertion struct {
	Version     string   `json:"version"`
	Schema      string   `json:"schema"`
	Field       string   `json:"field"`
	SourceField string   `json:"source_field,omitempty"`
	Required    []string `json:"required"`
}

var recordName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func (r RecordAssertion) Valid() bool {
	if (r.Version != RequiredRecordsV1 && r.Version != ExactSequenceV1) || len(r.Schema) == 0 || len(r.Schema) > 64 || !recordName.MatchString(r.Field) ||
		r.SourceField != "" && (!recordName.MatchString(r.SourceField) || r.SourceField == r.Field) || len(r.Required) == 0 || len(r.Required) > 64 {
		return false
	}
	for _, c := range r.Schema {
		if c < 33 || c > 126 {
			return false
		}
	}
	seen := make(map[string]bool)
	for _, name := range r.Required {
		if !recordName.MatchString(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

// RecordEvidence is a bounded projection of a single approved business field.
type RecordEvidence struct {
	Status       string   `json:"status"`
	Digest       string   `json:"sha256,omitempty"`
	Fingerprints []string `json:"fingerprints,omitempty"`
}

func RecordDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
