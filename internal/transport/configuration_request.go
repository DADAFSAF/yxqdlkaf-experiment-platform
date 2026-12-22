package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// configurationRequest validates before decoding into structs, maps or raw
// tool parameters. Neither Go maps nor PostgreSQL jsonb preserve duplicate keys.
type configurationRequest struct{ target any }

// Fixed schemas have no user-defined map keys, even inside nested references.
type fixedRequest struct{ target any }

func (r *fixedRequest) UnmarshalJSON(data []byte) error {
	return decodeStructuredRequest(data, r.target, fixedFields)
}

func (r *configurationRequest) UnmarshalJSON(data []byte) error {
	return decodeStructuredRequest(data, r.target, configurationFields)
}

type fieldScope uint8

const (
	configurationFields fieldScope = iota
	fixedFields
	inputNames
	userValues
)

// Only the names of input slots are free-form. Their values are typed sources.
func (scope fieldScope) child(key string) fieldScope {
	switch scope {
	case inputNames:
		return configurationFields
	case configurationFields:
		switch key {
		case "inputs":
			return inputNames
		case "variables", "assertions", "parameters", "parameter_overrides", "target_overrides":
			return userValues
		}
	}
	return scope
}

func decodeStructuredRequest(data []byte, target any, scope fieldScope) error {
	if !utf8.Valid(data) {
		return errAmbiguousConfiguration
	}
	tokens := json.NewDecoder(bytes.NewReader(data))
	tokens.UseNumber()
	if err := checkRequestValue(tokens, 0, "", "", scope); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(target)
}

var errAmbiguousConfiguration = errors.New("invalid or ambiguous configuration")

func checkRequestValue(dec *json.Decoder, depth int, parent, field string, scope fieldScope) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	if depth == 0 && token != json.Delim('{') {
		return errAmbiguousConfiguration
	}
	if scope == fixedFields && token == nil && !(depth == 1 && field == "required") {
		// The Go reassessment wire type emits null for an omitted required list.
		return errAmbiguousConfiguration
	}
	if depth == 1 {
		switch field {
		case "from_run_id", "base_version", "retrospective_id":
			id, ok := token.(string)
			if !ok || !validSelector(id) {
				return errAmbiguousConfiguration
			}
		case "budget_ms":
			if token == nil {
				return errAmbiguousConfiguration
			}
		case "from", "model_budget":
			if token != json.Delim('{') {
				return errAmbiguousConfiguration
			}
		}
	}
	if depth == 2 {
		switch parent {
		case "model_budget":
			if field == "limit" {
				if _, ok := token.(json.Number); !ok {
					return errAmbiguousConfiguration
				}
			} else if field != "pairs" || token != json.Delim('[') {
				return errAmbiguousConfiguration
			}
		case "target_overrides":
			if target, ok := token.(string); !ok || !validSelector(field) || !validSelector(target) {
				return errAmbiguousConfiguration
			}
		case "parameter_overrides":
			if !validSelector(field) || token != json.Delim('{') {
				return errAmbiguousConfiguration
			}
		}
	}
	switch v := token.(type) {
	case string:
		if strings.ContainsRune(v, 0) {
			return errAmbiguousConfiguration
		}
	case json.Delim:
		seen := make(map[string]struct{})
		for dec.More() {
			key := ""
			if v == '{' {
				name, err := dec.Token()
				if err != nil {
					return err
				}
				var ok bool
				key, ok = name.(string)
				if !ok || strings.ContainsRune(key, 0) {
					return errAmbiguousConfiguration
				}
				if _, exists := seen[key]; exists {
					return errAmbiguousConfiguration
				}
				seen[key] = struct{}{}
				if (scope == fixedFields || scope == configurationFields) && strings.IndexFunc(key, func(c rune) bool { return c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') }) >= 0 {
					return errAmbiguousConfiguration
				}
				if depth == 1 && field == "from" && key != "id" && key != "version" {
					return errAmbiguousConfiguration
				}
			}
			if err := checkRequestValue(dec, depth+1, field, key, scope.child(key)); err != nil {
				return err
			}
		}
		if depth == 1 && field == "model_budget" {
			if _, ok := seen["limit"]; !ok {
				return errAmbiguousConfiguration
			}
		}
		_, err = dec.Token()
	}
	return err
}
