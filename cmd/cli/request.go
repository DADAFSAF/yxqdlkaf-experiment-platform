package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"
)

type frozenPlan struct {
	ID         string `json:"plan_id"`
	Digest     string `json:"digest"`
	Generation string `json:"submission_generation"`
}

// decodeFrozenPlan reads the identity once from either a preview or a saved
// snapshot. Extra plan details are allowed, ambiguous identity fields are not.
func decodeFrozenPlan(raw []byte) (frozenPlan, bool) {
	var p frozenPlan
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return p, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return p, false
	}
	fields := map[string]*string{"plan_id": &p.ID, "digest": &p.Digest, "submission_generation": &p.Generation}
	var skip json.RawMessage
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return p, false
		}
		key, ok := tok.(string)
		if !ok {
			return p, false
		}
		name := strings.ToLower(key)
		dest, known := fields[name]
		if !known {
			if d.Decode(&skip) != nil {
				return p, false
			}
			continue
		}
		if key != name || dest == nil || d.Decode(dest) != nil {
			return p, false
		}
		fields[name] = nil
	}
	return p, segment.MatchString(p.ID) && hexDigest.MatchString(p.Digest) && validWriteKey(p.Generation) && !strings.Contains(p.Generation, ":")
}

func validWriteKey(key string) bool {
	return key != "" && len(key) <= 256 && utf8.ValidString(key) && strings.TrimSpace(key) == key && !strings.ContainsAny(key, ",\x00\r\n")
}

func (c *call) request(ctx context.Context, in io.Reader) (*http.Request, error) {
	method, kind := http.MethodGet, "application/json"
	key := c.key
	var body io.Reader
	switch c.name {
	case "upload":
		method, kind = http.MethodPost, "application/octet-stream"
		// Include the overflow byte so an oversized stream cannot publish a truncated flow.
		body = io.LimitReader(in, 100_000_001)
	case "cancel":
		method = http.MethodPost
		raw, err := json.Marshal(map[string]string{"reason": c.reason})
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	default:
		if c.input != "" {
			method = http.MethodPost
			limit := int64(1 << 20)
			if c.name == "submit" {
				limit = 32 << 20
			}
			raw, err := io.ReadAll(io.LimitReader(in, limit+1))
			if err != nil {
				return nil, fmt.Errorf("read input: %w", err)
			}
			raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
			if int64(len(raw)) > limit || !json.Valid(raw) {
				return nil, errors.New("expected one JSON document within the size limit")
			}
			if c.name == "reconcile" {
				var receipt struct {
					Operation string `json:"operation_id"`
					Sequence  int64  `json:"receipt_seq"`
				}
				if json.Unmarshal(raw, &receipt) != nil || strings.TrimSpace(receipt.Operation) == "" || receipt.Sequence < 1 {
					return nil, errors.New("reconcile requires the original operation_id and positive receipt_seq")
				}
				c.operation = receipt.Operation
			}
			if c.name == "copy" {
				raw, err = copyDraft(raw, c.project)
				if err != nil {
					return nil, err
				}
			}
			switch c.name {
			case "copy", "create", "revise":
				if err := json.Unmarshal(raw, &c.scenarioWrite); err != nil {
					return nil, err
				}
			}
			if c.name == "submit" {
				plan, ok := decodeFrozenPlan(raw)
				if !ok {
					return nil, errors.New("submit requires the original preview or plan response including its generation and digest")
				}
				key = plan.Generation + ":" + key
				submission := map[string]string{"plan_id": plan.ID, "plan_digest": plan.Digest}
				if c.retryOf != "" {
					submission["retry_of"] = c.retryOf
				}
				raw, err = json.Marshal(submission)
				if err != nil {
					return nil, err
				}
			}
			body = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", kind)
	}
	if key != "" {
		if !validWriteKey(c.key) || !validWriteKey(key) {
			return nil, errors.New("invalid idempotency key")
		}
		req.Header.Set("Idempotency-Key", key)
	}
	return req, nil
}

func (c call) execute(ctx context.Context, client *http.Client, in io.Reader, out io.Writer) error {
	if c.file != "" && c.file != "-" {
		f, err := os.Open(c.file)
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	req, err := c.request(ctx, in)
	if err != nil {
		return err
	}
	if c.name == "download" {
		return c.download(client, req)
	}
	res, err := client.Do(req)
	if err != nil {
		return c.transportError(req, err)
	}
	defer res.Body.Close()
	return c.response(req, res, out)
}

// Preserve the exact JSON values in a saved definition, including integer IDs
// that cannot be represented by a float64. The server assigns a new identity.
func copyDraft(raw []byte, project string) ([]byte, error) {
	envelope := copyFields(raw)
	draft := copyFields(envelope["configuration"])
	ref := copyFields(draft["ref"])
	var id, version, original string
	if len(ref) != 2 || json.Unmarshal(ref["id"], &id) != nil || !segment.MatchString(id) ||
		json.Unmarshal(ref["version"], &version) != nil || !segment.MatchString(version) ||
		json.Unmarshal(draft["project_id"], &original) != nil || strings.TrimSpace(original) == "" {
		return nil, errors.New("copy requires the response from an exact saved scenario version")
	}
	draft["from"] = draft["ref"]
	delete(draft, "ref")
	// The new source is this saved version, not the Run that once created it.
	delete(draft, "from_run_id")
	if project != "" && project != original {
		delete(draft, "reset")
		encoded, err := json.Marshal(project)
		if err != nil {
			return nil, err
		}
		draft["project_id"] = encoded
	}
	return json.Marshal(draft)
}

// Validate each object that copyDraft rewrites before map decoding can discard
// duplicate fields. The server validates nested step definitions unchanged.
func copyFields(raw []byte) map[string]json.RawMessage {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || strings.ToLower(key) != key || fields[key] != nil {
			return nil
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil
		}
		fields[key] = value
	}
	return fields
}
