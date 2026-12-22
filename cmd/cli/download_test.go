package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEvidenceTransfer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		data, run string
	}{
		{"ok", 200, "body", "r"}, {"partial", 206, "body", "r"}, {"truncated", 200, "bod", "r"},
		{"wrong", 200, "Body", "r"}, {"overflow", 200, "bodyx", "r"}, {"identity", 200, "body", "other"},
		{"chunked-short", 200, "bod", "r"}, {"chunked-long", 200, "bodyx", "r"},
		{"range", 200, "body", "r"}, {"expired", 410, "", "r"}, {"cleanup", 409, "", "r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("report_id") != "rep" || r.URL.Query().Get("report_version") != "v2" {
					t.Error("missing report selector")
				}
				if r.URL.Path == "/api/v3/runs/r/evidence/e" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"run_id":%q,"evidence_id":"e","artifact":{"ref":{"id":"file","version":"2"},"size_bytes":4,"sha256":"%x"}}`, tc.run, sha256.Sum256([]byte("body")))
					return
				}
				if tc.status >= 400 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					io.WriteString(w, `{"code":"artifact_unavailable"}`)
					return
				}
				if tc.name == "range" {
					w.Header().Set("Content-Range", "bytes 0-3/10")
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				w.WriteHeader(tc.status)
				if strings.HasPrefix(tc.name, "chunked-") {
					w.(http.Flusher).Flush()
				}
				io.WriteString(w, tc.data)
			}))
			defer s.Close()
			path := filepath.Join(t.TempDir(), "result")
			run := func() (int, string, string) {
				return invoke(t, s, "", "download", "--report-id", "rep", "--report-version", "v2", "--output", path, "r", "e")
			}
			code, _, diag := run()
			if tc.name == "ok" {
				if code != 0 {
					t.Fatal(diag)
				}
				if code, _, _ := run(); code == 0 {
					t.Fatal("overwrote existing evidence")
				}
				if b, err := os.ReadFile(path); err != nil || string(b) != "body" {
					t.Fatal(err, string(b))
				}
			} else {
				if _, err := os.Stat(path); code == 0 || !os.IsNotExist(err) {
					t.Fatalf("invalid download published: %d %v", code, err)
				}
				if tc.status >= 400 && !strings.Contains(diag, fmt.Sprint(tc.status)) {
					t.Fatal(diag)
				}
			}
		})
	}
}

func TestUploadChecksRequestedFile(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		io.WriteString(w, `{"ref":{"id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","version":"2"}}`)
	}))
	defer s.Close()
	code, out, diag := invoke(t, s, "flow", "upload", "--project-id", "shop", "--file-id", strings.Repeat("a", 32), "--key", "test", "-")
	if code == 0 || out != "" || !strings.Contains(diag, "unconfirmed") {
		t.Fatal(code, out, diag)
	}
}
