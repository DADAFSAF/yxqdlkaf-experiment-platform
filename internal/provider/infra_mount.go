package provider

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Machine responses contain arbitrary paths and diagnostics. Decode only
// the exact fields providing the observation. Reject duplicate map keys.
func mountResult(top map[string]json.RawMessage) (*contract.MountObservation, bool) {
	m := uniqueObjectFields(top["mount_status"])
	health := uniqueObjectFields(m["health"])
	root := uniqueObjectFields(uniqueObjectFields(m["mounts"])["/"])
	if !bytes.Equal(root["exists"], []byte("true")) || (!bytes.Equal(root["lvm"], []byte("true")) && !bytes.Equal(root["lvm"], []byte("false"))) {
		return nil, false
	}
	if len(top) != 2 || fieldText(top["status"]) != "ready" || m["reason"] != nil || fieldText(root["target"]) != "/" ||
		fieldText(root["source"]) == "" || fieldText(root["fstype"]) == "" {
		return nil, false
	}
	checked, err := time.Parse(time.RFC3339Nano, fieldText(m["checked_at"]))
	if err != nil || checked.IsZero() {
		return nil, false
	}
	status := fieldText(m["status"])
	if status != "root_lvm" && status != "separate_lvm" && status != "non_lvm" {
		return nil, false
	}
	state := fieldText(health["status"])
	if state != "healthy" && state != "attention" {
		return nil, false
	}
	return &contract.MountObservation{CheckedAt: checked.UTC(), Status: status, Health: state, RootLVM: bytes.Equal(root["lvm"], []byte("true")), RootUUID: fieldText(root["uuid"])}, true
}
