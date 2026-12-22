package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// exactRequestFields binds a single-use set of exact wire names. Struct decoding alone
// accepts case aliases, overwrites duplicate fields and treats null as omission.
type exactRequestFields map[string]any

func (fields exactRequestFields) UnmarshalJSON(body []byte) error {
	invalid := errors.New("invalid request fields")
	if !utf8.Valid(body) {
		return invalid
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return invalid
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := name.(string)
		dest := fields[key]
		if !ok || dest == nil {
			return invalid
		}
		delete(fields, key)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if bytes.Equal(value, []byte("null")) {
			return invalid
		}
		item := json.NewDecoder(bytes.NewReader(value))
		item.DisallowUnknownFields()
		if err := item.Decode(dest); err != nil {
			return err
		}
		if ref, ok := dest.(*string); ok && (*ref == "" || strings.TrimSpace(*ref) != *ref || strings.ContainsRune(*ref, 0)) {
			return invalid
		}
	}
	_, err := dec.Token()
	return err
}
