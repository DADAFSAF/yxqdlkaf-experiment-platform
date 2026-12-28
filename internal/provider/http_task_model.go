package provider

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var taskTrace = regexp.MustCompile("^[0-9a-f]{32}$")

func taskModelFacts(fields map[string]json.RawMessage, id string, rule contract.RecordAssertion) *contract.RemoteFacts {
	count := func(name string) *int64 {
		var n int64
		raw := fields[name]
		if string(raw) == "null" || json.Unmarshal(raw, &n) != nil || n < 0 || n > 9007199254740991 {
			return nil
		}
		return &n
	}
	facts := &contract.RemoteFacts{ExecutionMS: count("execution_ms"), QueueWaitMS: count("queue_wait_ms"), MCPCalls: count("mcp_calls")}
	if string(fields["usage_complete"]) == "true" {
		facts.ModelCalls = count("real_model_calls")
		facts.TotalTokens = count("total_tokens")
		facts.CostUSDMicros = count("cost_usd_micros")
	}
	facts.TraceID = taskTraceID(fields)
	facts.Records = taskRecords(fields["result"], id, rule)
	return facts
}

// Accept the legacy flat ID only when the nested trace is absent. A
// malformed or ambiguous trace cannot invalidate release or usage facts.
func taskTraceID(fields map[string]json.RawMessage) string {
	if raw, nested := fields["trace"]; nested {
		if _, flat := fields["trace_id"]; flat {
			return ""
		}
		fields = UniqueObjectFields(raw)
	}
	for key := range fields {
		if key != "trace_id" && strings.EqualFold(key, "trace_id") {
			return ""
		}
	}
	id := FieldText(fields["trace_id"])
	if !taskTrace.MatchString(id) || id == "00000000000000000000000000000000" {
		return ""
	}
	return id
}

// Project only the selected field. A remote verdict never becomes a local score.
func taskRecords(raw json.RawMessage, id string, rule contract.RecordAssertion) *contract.RecordEvidence {
	out := &contract.RecordEvidence{Status: "missing_output"}
	result := UniqueObjectFields(raw)
	if result == nil {
		return out
	}
	if FieldText(result["schema_version"]) != rule.Schema {
		out.Status = "schema_mismatch"
		return out
	}
	business := UniqueObjectFields(result["business"])
	if rule.SourceField != "" && FieldText(business[rule.SourceField]) != id {
		out.Status = "source_mismatch"
		return out
	}
	data := business[rule.Field]
	if len(data) == 0 {
		return out
	}
	if len(data) > 8192 {
		out.Status = "output_too_large"
		return out
	}
	var rows []json.RawMessage
	out.Status = "invalid_format"
	out.Digest = contract.RecordDigest(data)
	if json.Unmarshal(data, &rows) != nil || rows == nil {
		return out
	}
	if len(rows) > 512 {
		return &contract.RecordEvidence{Status: "output_too_large"}
	}
	fingerprints := make([]string, len(rows))
	for i, rawRow := range rows {
		row := FieldText(rawRow)
		if strings.TrimSpace(row) == "" {
			return out
		}
		fingerprints[i] = contract.RecordDigest([]byte(row))
	}
	out.Status, out.Fingerprints = "available", fingerprints
	return out
}
