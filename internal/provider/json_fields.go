package provider

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"unicode/utf8"
)

// FieldText reads a JSON string and treats an invalid field as absent.
func FieldText(b json.RawMessage) string {
	var s string
	if json.Unmarshal(b, &s) != nil {
		return ""
	}
	return s
}

// UniqueObjectFields rejects duplicate decoded names at this object level.
func UniqueObjectFields(raw []byte) map[string]json.RawMessage {
	return objectFields(raw)
}

// Duplicate optional fields become null. Identity and control fields must
// always be unique, even when the duplicate values agree.
func objectFields(raw []byte, optional ...string) map[string]json.RawMessage {
	if !utf8.Valid(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil
		}
		if _, duplicate := out[key]; duplicate {
			if !slices.Contains(optional, key) {
				return nil
			}
			value = json.RawMessage("null")
		}
		out[key] = value
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return out
}
