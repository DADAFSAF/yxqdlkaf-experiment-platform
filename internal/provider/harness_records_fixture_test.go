package provider

import (
	"bytes"
	"encoding/json"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// projectRecordEvidence only reads the field selected by the original binding.
// Expected records stay out of the child request and the observed values are hashed.
func projectRecordEvidence(result map[string]json.RawMessage, handle string, rule contract.RecordAssertion) *contract.RecordEvidence {
	evidence := &contract.RecordEvidence{Status: "missing_output"}
	domain := uniqueObjectFields(result["domain_result"])
	if domain == nil && result["domain_result"] != nil {
		evidence.Status = "invalid_format"
		return evidence
	}
	schema := fieldText(domain["schema_version"])
	if schema == "" {
		return evidence
	}
	if schema != rule.Schema {
		evidence.Status = "schema_mismatch"
		return evidence
	}
	fields := uniqueObjectFields(domain["business"])
	if fields == nil && domain["business"] != nil {
		evidence.Status = "invalid_format"
		return evidence
	}
	if rule.SourceField != "" {
		var source string
		if json.Unmarshal(fields[rule.SourceField], &source) != nil || source == "" {
			evidence.Status = "missing_source"
			return evidence
		}
		if source != handle {
			evidence.Status = "source_mismatch"
			return evidence
		}
	}
	data := fields[rule.Field]
	if len(data) == 0 {
		return evidence
	}
	if len(data) > 8192 {
		evidence.Status = "output_too_large"
		return evidence
	}
	evidence.Digest = contract.RecordDigest(data)
	evidence.Status = "invalid_format"
	var items []json.RawMessage
	if json.Unmarshal(data, &items) != nil || items == nil {
		return evidence
	}
	if len(items) > 512 {
		evidence.Status = "output_too_large"
		return evidence
	}
	hashes := make([]string, 0, len(items))
	for _, item := range items {
		var value string
		if bytes.Equal(item, []byte("null")) || json.Unmarshal(item, &value) != nil || value == "" {
			return evidence
		}
		hashes = append(hashes, contract.RecordDigest([]byte(value)))
	}
	evidence.Status = "available"
	evidence.Fingerprints = hashes
	return evidence
}
