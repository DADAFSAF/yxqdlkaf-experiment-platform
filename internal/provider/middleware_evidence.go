package provider

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// Compare the public plan Infra copies from the preflight into the deployment.
// Registration hashes describe the frozen targets, not their current state.
func middlewarePlanDigest(m MiddlewareIdentity, raw []byte) string {
	plan := uniqueObjectFields(raw)
	groups := uniqueObjectFields(plan["instances"])
	var requested []json.RawMessage
	if fieldText(plan["format"]) != "middleware_batch" || json.Unmarshal(m.Requests, &requested) != nil || len(requested) == 0 || len(requested) != len(groups) || len(requested) != len(m.Instances) {
		return ""
	}
	for i, id := range m.Instances {
		group := uniqueObjectFields(groups[id])
		want := uniqueObjectFields(requested[i])
		got := uniqueObjectFields(group["request"])
		if fieldText(got["instance_id"]) != id || fieldText(want["type"]) == "" || fieldText(got["type"]) != fieldText(want["type"]) || !matchingRoles(want["role_bindings"], got["role_bindings"], group["deployment_machine_hashes"], uniqueObjectFields(group["frozen_plan"])["units"]) {
			return ""
		}
	}
	var canonical any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&canonical) != nil {
		return ""
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func matchingRoles(request, actual, hashes, units json.RawMessage) bool {
	hosts := map[string]bool{}
	want, got, machines := uniqueObjectFields(request), uniqueObjectFields(actual), uniqueObjectFields(hashes)
	if len(want) == 0 || len(want) != len(got) {
		return false
	}
	for role, raw := range want {
		var expected, observed []string
		if role == "" || json.Unmarshal(raw, &expected) != nil || json.Unmarshal(got[role], &observed) != nil || len(expected) == 0 {
			return false
		}
		slices.Sort(expected)
		slices.Sort(observed)
		if !slices.Equal(expected, observed) {
			return false
		}
		for i, host := range expected {
			hosts[host] = true
			hash, err := hex.DecodeString(fieldText(machines[host]))
			if host == "" || i > 0 && host == expected[i-1] || err != nil || len(hash) != sha256.Size {
				return false
			}
		}
	}
	var deployed []json.RawMessage
	if json.Unmarshal(units, &deployed) != nil || len(deployed) == 0 {
		return false
	}
	for _, item := range deployed {
		unit := uniqueObjectFields(item)
		if !hosts[fieldText(unit["target_id"])] || fieldText(unit["unit_id"]) == "" {
			return false
		}
	}
	return true
}

// Only return bounded classifications. Never expose raw plans, machine hashes,
// credential references, logs or tool output through the event API.
func deploymentEvidence(m MiddlewareIdentity, raw []byte, status string) string {
	v := uniqueObjectFields(raw)
	digest := middlewarePlanDigest(m, v["plan"])
	if m.PlanDigest == "" || digest == "" {
		return "binding_unconfirmed"
	}
	if digest != m.PlanDigest {
		return "binding_changed"
	}
	if status != "succeeded" && status != "failed" && status != "skipped" {
		return "awaiting_result"
	}
	groups := uniqueObjectFields(uniqueObjectFields(v["plan"])["instances"])
	results := uniqueObjectFields(uniqueObjectFields(v["result"])["instances"])
	if len(results) != len(groups) {
		return "checks_missing"
	}
	for _, id := range m.Instances {
		if verdict := instanceEvidence(groups[id], results[id]); verdict != "checks_passed" {
			return verdict
		}
	}
	if status != "succeeded" {
		return "checks_missing"
	}
	return "checks_passed"
}

type unitIdentity struct{ unit, target string }

func instanceEvidence(plan, result json.RawMessage) string {
	group := uniqueObjectFields(plan)
	var expected, actual, checks []json.RawMessage
	if json.Unmarshal(uniqueObjectFields(group["frozen_plan"])["units"], &expected) != nil || len(expected) == 0 ||
		json.Unmarshal(uniqueObjectFields(result)["units"], &actual) != nil || len(actual) != len(expected) ||
		json.Unmarshal(uniqueObjectFields(group["effective_inputs"])["readiness_checks"], &checks) != nil {
		return "checks_missing"
	}
	required := map[string]bool{}
	for _, raw := range checks {
		c := uniqueObjectFields(raw)
		name := fieldText(c["name"])
		if name == "" || (string(c["required"]) != "true" && string(c["required"]) != "false") {
			return "checks_missing"
		}
		if string(c["required"]) == "true" {
			if required[name] {
				return "checks_missing"
			}
			required[name] = true
		}
	}
	if len(required) == 0 {
		return "checks_missing"
	}
	units := map[unitIdentity]bool{}
	for _, raw := range expected {
		u := uniqueObjectFields(raw)
		key := unitIdentity{fieldText(u["unit_id"]), fieldText(u["target_id"])}
		if key.unit == "" || key.target == "" || units[key] {
			return "checks_missing"
		}
		units[key] = true
	}
	for _, raw := range actual {
		u := uniqueObjectFields(raw)
		key := unitIdentity{fieldText(u["unit_id"]), fieldText(u["target_id"])}
		if !units[key] {
			return "checks_missing"
		}
		delete(units, key)
		if fieldText(u["status"]) == "failed" {
			return "checks_failed"
		}
		if fieldText(u["status"]) != "succeeded" || !verifiedChecks(u["checks"], required) {
			return "checks_missing"
		}
	}
	return "checks_passed"
}

func verifiedChecks(raw json.RawMessage, required map[string]bool) bool {
	var checks []json.RawMessage
	if json.Unmarshal(raw, &checks) != nil {
		return false
	}
	seen := map[string]bool{}
	for _, item := range checks {
		check := uniqueObjectFields(item)
		name := fieldText(check["name"])
		if name == "" || seen[name] {
			return false
		}
		seen[name] = true
		if !required[name] {
			if string(check["required"]) != "false" {
				return false
			}
			continue
		}
		var refs []string
		if string(check["required"]) != "true" || fieldText(check["status"]) != "succeeded" || json.Unmarshal(check["evidence"], &refs) != nil || len(refs) == 0 {
			return false
		}
		for _, ref := range refs {
			if strings.TrimSpace(ref) == "" {
				return false
			}
		}
	}
	for name := range required {
		if !seen[name] {
			return false
		}
	}
	return true
}
