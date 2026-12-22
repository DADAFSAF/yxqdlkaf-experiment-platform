package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func invoke(t *testing.T, server *httptest.Server, input string, args ...string) (int, string, string) {
	t.Helper()
	var out, diag bytes.Buffer
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	code := run(t.Context(), append([]string{"--port", port}, args...), strings.NewReader(input), &out, &diag)
	return code, out.String(), diag.String()
}

func TestSubmitPinsFrozenRequest(t *testing.T) {
	digest := strings.Repeat("e", 64)
	plan := `{"plan_id":"abc","digest":"` + digest + `","submission_generation":"original","bindings":[{}]}`
	seen := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.RequestURI() != "/api/v3/runs" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		seen <- r.Header.Get("Idempotency-Key") + " " + string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		io.WriteString(w, `{"run_id":"original-run","status":"accepted"}`)
	}))
	defer srv.Close()
	for range 2 {
		status, out, diag := invoke(t, srv, plan, "submit", "--key", "same", "-")
		if status != 0 || out != `{"run_id":"original-run","status":"accepted"}` || diag != "" {
			t.Fatal(status, out, diag)
		}
		if got := <-seen; got != `original:same {"plan_digest":"`+digest+`","plan_id":"abc"}` {
			t.Fatal(got)
		}
	}
}

func TestBadArgumentsNeverSend(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected API request", r.URL) }))
	defer s.Close()
	for _, args := range []string{"submit -", "submit --key k -", "cancel --key k --reason why run", "events --event-stream-version old run", "run ../other", "plan %2F", "run http://example.com", "upload --key k -", "samples --project-id a --project-id b", "download --output x --report-id half r e", "create --port 8095 -", "copy -", "reconcile --key k r -", "reconciliation r", "submit --key k --retry-of ../r -"} {
		code, out, _ := invoke(t, s, "{}", strings.Fields(args)...)
		if code == 0 || out != "" {
			t.Errorf("accepted %s", args)
		}
	}
}

func TestSnapshotControlAndConflict(t *testing.T) {
	version := strings.Repeat("a", 64)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("event_stream_version") != version {
			t.Error("lost original stream")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/runs/run1/events":
			if r.Method != "GET" || r.URL.Query().Get("after_seq") != "0" {
				t.Error("wrong initial cursor")
			}
			io.WriteString(w, `{"event_stream_version":"`+version+`","events":[],"next_after_seq":0,"has_more":false}`)
		case "/api/v3/runs/run1/cancel":
			body, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.Header.Get("Idempotency-Key") != "cancel1" || string(body) != `{"reason":"manual"}` {
				t.Error("wrong cancellation")
			}
			w.WriteHeader(409)
			io.WriteString(w, `{"code":"event_stream_changed"}`)
		default:
			t.Error("unexpected path")
		}
	}))
	defer s.Close()
	status, _, diag := invoke(t, s, "", "events", "--event-stream-version", version, "run1")
	if status != 0 {
		t.Fatal(diag)
	}
	status, out, diag := invoke(t, s, "", "cancel", "--key", "cancel1", "--reason", "manual", "--event-stream-version", version, "run1")
	if status == 0 || out != "" || !strings.Contains(diag, "event_stream_changed") {
		t.Fatal(status, out, diag)
	}
}

func TestCopyUsesExactSourceWithoutRounding(t *testing.T) {
	raw, err := copyDraft([]byte(`{"configuration":{"project_id":"A","ref":{"id":"source","version":"v2"},"from":{"id":"old","version":"v1"},"from_run_id":"ancestor","variables":{"key":9007199254740993}}}`), "B")
	var v map[string]json.RawMessage
	if err != nil || json.Unmarshal(raw, &v) != nil || v["ref"] != nil || v["from_run_id"] != nil || string(v["from"]) != `{"id":"source","version":"v2"}` || string(v["project_id"]) != `"B"` || string(v["variables"]) != `{"key":9007199254740993}` {
		t.Fatal(err, string(raw))
	}
}

func TestCopyResetScope(t *testing.T) {
	const source = `{"configuration":{"ref":{"id":"id","version":"v1"},"project_id":"A","reset":{"approval":{"id":"approved","version":"v1"}}}}`
	for _, project := range []string{"", "A", "B"} {
		raw, err := copyDraft([]byte(source), project)
		var v map[string]json.RawMessage
		if err != nil || json.Unmarshal(raw, &v) != nil || (v["reset"] != nil) != (project != "B") {
			t.Errorf("project %q: %s %v", project, raw, err)
		}
	}
	for _, bad := range []string{
		strings.Replace(source, `"project_id":`, `"project_id":"B","project_id":`, 1),
		strings.Replace(source, `"version":`, `"version":"v2","version":`, 1),
		strings.Replace(source, `"configuration":`, `"configuration":{},"configuration":`, 1),
	} {
		if _, err := copyDraft([]byte(bad), "B"); err == nil {
			t.Error("ambiguous source accepted")
		}
	}
}

func TestNoRedirectOrPartialDownloads(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/other", 307)
	}))
	defer s.Close()
	if status, _, _ := invoke(t, s, "", "run", "original"); status == 0 {
		t.Fatal("redirect accepted")
	}
	name := filepath.Join(t.TempDir(), "out")
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("first")))
	if err := saveBody(name, io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF)), 10, digest); err == nil {
		t.Fatal("truncated body accepted")
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("partial file left behind")
	}
	if err := saveBody(name, strings.NewReader("first"), 5, digest); err != nil {
		t.Fatal(err)
	}
	if err := saveBody(name, strings.NewReader("second"), 5, digest); err == nil {
		t.Fatal("overwrote evidence")
	}
	if raw, err := os.ReadFile(name); err != nil || string(raw) != "first" {
		t.Fatal(err, string(raw))
	}
}

func TestCopyReceiptMatchesNewScenario(t *testing.T) {
	const source = `{"configuration":{"ref":{"id":"source","version":"v2"},"project_id":"A"}}`
	const ok = `{"configuration":{"ref":{"id":"new","version":"v1"},"from":{"id":"source","version":"v2"},"project_id":"B"}}`
	for _, response := range []string{ok, strings.Replace(ok, "new", "source", 1), strings.Replace(ok, "v2", "v3", 1), strings.Replace(ok, "B", "A", 1), strings.Replace(ok, "v1", "v2", 1)} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(201)
			io.WriteString(w, response)
		}))
		code, out, _ := invoke(t, s, source, "copy", "--project-id", "B", "-")
		s.Close()
		if (code == 0) != (response == ok) || (out != "") != (response == ok) {
			t.Errorf("response %s: code %d output %s", response, code, out)
		}
	}
}
