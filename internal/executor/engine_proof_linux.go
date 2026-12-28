package executor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

var errEngineObjectGone = errors.New("original engine object no longer exists")

// A proxy can return its own 404. Only a complete, unambiguous response
// naming the requested resource establishes absence. Ignore extra API fields.
type engineFields map[string]json.RawMessage

func readEngineFields(r io.Reader, limit int64) engineFields {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return nil
	}
	fields := make(engineFields)
	seen := make(map[string]bool)
	for dec.More() {
		tok, err := dec.Token()
		name, ok := tok.(string)
		var value json.RawMessage
		folded := strings.ToUpper(name)
		if err != nil || !ok || seen[folded] || dec.Decode(&value) != nil {
			return nil
		}
		seen[folded] = true
		fields[name] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(json.RawMessage)) != io.EOF {
		return nil
	}
	return fields
}

// Inspect only protocol objects. Data maps such as labels and annotations
// remain opaque and may legitimately contain case-sensitive keys.
func engineObject(raw json.RawMessage) engineFields {
	return readEngineFields(bytes.NewReader(raw), int64(len(raw)))
}

func (f engineFields) text(key string) string {
	var s string
	if json.Unmarshal(f[key], &s) != nil {
		return ""
	}
	return s
}

func (f engineFields) single(key string) engineFields {
	var entries []json.RawMessage
	if json.Unmarshal(f[key], &entries) != nil || len(entries) != 1 {
		return nil
	}
	return engineObject(entries[0])
}

func (f engineFields) matches(key, value string) bool {
	var s string
	raw := f[key]
	return len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil && s == value
}

// Some proxies omit type metadata. An explicit conflicting value, including
// null, cannot identify the requested object.
func (f engineFields) matchesIfPresent(key, value string) bool {
	return f[key] == nil || f.matches(key, value)
}

func (f engineFields) notFound(kind, name string) bool {
	if !f.matches("kind", "Status") || !f.matchesIfPresent("apiVersion", "v1") ||
		!f.matchesIfPresent("status", "Failure") || string(f["code"]) != "404" || !f.matches("reason", "NotFound") {
		return false
	}
	details := readEngineFields(bytes.NewReader(f["details"]), 4096)
	if !details.matches("kind", kind) || !details.matches("name", name) {
		return false
	}
	if kind == "jobs" {
		return details.matches("group", "batch")
	}
	return kind == "namespaces" && details.matchesIfPresent("group", "")
}

func (t engineTask) createRejection(path string, body io.Reader) error {
	status := readEngineFields(body, 4096)
	if t.target.Mode == "docker" && path == "/v1.45/containers/create?name="+t.name && status.matches("message", "No such image: "+t.target.Image) {
		return contract.ErrImageUnavailable
	}
	if t.target.Mode == "k8s" && path == t.jobs() && status.notFound("namespaces", t.target.Namespace) {
		return contract.ErrNamespaceUnavailable
	}
	return nil
}

func (t engineTask) confirmsAbsence(method, path string, body io.Reader) bool {
	if t.uid == "" || method != http.MethodGet && method != http.MethodDelete {
		return false
	}
	status := readEngineFields(body, 4096)
	if t.target.Mode == "docker" {
		resource := "/v1.45" + t.resource()
		if method == http.MethodGet {
			resource += "/json"
		} else {
			resource += "?force=true&v=true"
		}
		return path == resource && status.matches("message", "No such container: "+t.uid)
	}
	return path == t.resource() && status.notFound("jobs", t.name)
}

// An alternate spelling of an optional protocol key is not an omission.
func (f engineFields) aliases(keys ...string) bool {
	for field := range f {
		for _, key := range keys {
			if field != key && strings.EqualFold(field, key) {
				return true
			}
		}
	}
	return false
}

// A partial page proves neither uniqueness during observation nor absence
// during release. Use the same completeness checks for both reads.
func readPodList(body io.Reader, items *[]json.RawMessage) error {
	list := readEngineFields(body, 2<<20)
	if list.aliases("kind", "apiVersion", "metadata", "items") || list["kind"] != nil && !list.matches("kind", "PodList") ||
		list["apiVersion"] != nil && !list.matches("apiVersion", "v1") {
		return ErrProcessUnverified
	}
	if raw := list["metadata"]; raw != nil {
		meta := readEngineFields(bytes.NewReader(raw), 2<<20)
		if meta == nil || meta.aliases("continue", "remainingItemCount") || meta["continue"] != nil && !meta.matches("continue", "") ||
			meta["remainingItemCount"] != nil && string(meta["remainingItemCount"]) != "0" {
			return ErrProcessUnverified
		}
	}
	if json.Unmarshal(list["items"], items) != nil || *items == nil {
		return ErrProcessUnverified
	}
	return nil
}

func confirmEmptyPods(body io.Reader) error {
	var pods []json.RawMessage
	if readPodList(body, &pods) != nil || len(pods) != 0 {
		return ErrProcessUnverified
	}
	return nil
}
