package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// These small, bounded deployment records can change admission or confirm a
// completed operation. encoding/json otherwise merges repeated objects and
// accepts a later field as a replacement, even with DisallowUnknownFields.
func decodeDeploymentJSON(raw []byte, dst any) error {
	invalid := errors.New("invalid or ambiguous deployment JSON")
	if !utf8.Valid(raw) {
		return invalid
	}
	if !uniqueDeploymentObject(bytes.NewReader(raw), nil) {
		return invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return invalid
	}
	return nil
}

// The manifest can check required fields during the duplicate-key scan,
// before decoding a missing field into a legitimate zero value.
type deploymentFieldCheck func(parent string, keys map[string]bool) bool

func uniqueDeploymentObject(r io.Reader, check deploymentFieldCheck) bool {
	tokens := json.NewDecoder(r)
	tokens.UseNumber()
	first, err := tokens.Token()
	if err != nil || first != json.Delim('{') || !uniqueDeploymentFields(tokens, first, "", check) {
		return false
	}
	_, err = tokens.Token()
	return err == io.EOF
}

func uniqueDeploymentFields(dec *json.Decoder, token json.Token, parent string, check deploymentFieldCheck) bool {
	delim, ok := token.(json.Delim)
	if !ok {
		return token != nil
	}
	seen := map[string]bool{}
	for dec.More() {
		fieldName := parent // Each array element belongs to the enclosing field.
		if delim == '{' {
			k, err := dec.Token()
			field, ok := k.(string)
			// All contracted keys are ASCII. Reject aliases such as long s
			// that encoding/json folds to ASCII but ToLower does not.
			if err != nil || !ok || len(field) != utf8.RuneCountInString(field) {
				return false
			}
			key := strings.ToLower(field)
			if seen[key] {
				return false
			}
			seen[key] = true
			fieldName = key
		}
		child, err := dec.Token()
		if err != nil || !uniqueDeploymentFields(dec, child, fieldName, check) {
			return false
		}
	}
	_, err := dec.Token()
	return err == nil && (delim != '{' || check == nil || check(parent, seen))
}

func readDeploymentFile(path string, limit int64, dst any) error {
	f, err := openDeploymentInput(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("invalid deployment record")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return errors.New("cannot read deployment record within size limit")
	}
	return decodeDeploymentJSON(raw, dst)
}
