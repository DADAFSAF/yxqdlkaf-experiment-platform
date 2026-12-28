package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Use the same private socket and HTTP client as --online-backup and
// --cleanup-expired. A malformed success must never reach the scheduler.
func TestMaintenanceReceipt(t *testing.T) {
	backup := `{"platform":"proving-ground-v3/1","status":"complete","directory":"a/p","point_id":"p","database":"fixture","snapshot_at":"2025-01-01T00:00:00Z","completed_at":"2025-01-01T00:00:03Z","payload_bytes":10,"versions":0,"manifest_sha256":"` + strings.Repeat("b", 64) + `"}`
	const complete = `{"expired":1,"deferred":2,"failed":0,"complete":true}`
	for _, tc := range []struct {
		name, action, body string
		valid              bool
	}{
		{"backup", "backup", backup, true},
		{"reversed_time", "backup", strings.Replace(backup, "2025-01-01T00:00:03", "2024-12-31T23:59:59", 1), false},
		{"empty", "backup", "", false},
		{"incomplete", "backup", `{"status":"complete"}`, false},
		{"wrong_action", "backup", complete, false},
		{"invalid_digest", "backup", `{"platform":"proving-ground-v3/1","status":"complete","directory":"a/p","point_id":"p","database":"fixture","snapshot_at":"2025-01-01T00:00:00Z","completed_at":"2025-01-01T00:00:03Z","payload_bytes":10,"versions":0,"manifest_sha256":"bad"}`, false},
		{"partial", "cleanup", `{"complete":true}`, false},
		{"contradiction", "cleanup", `{"expired":1,"deferred":0,"failed":1,"complete":true}`, false},
		{"overwritten", "cleanup", `{"expired":0,"deferred":0,"failed":1,"FAILED":0,"complete":true}`, false},
		{"trailing", "cleanup", complete + complete, false},
		{"valid", "cleanup", complete, true},
		{"timeout", "backup", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := maintenancePath(root)
			if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.URL.Path != "/"+tc.action {
					t.Error("wrong request")
				}
				if tc.name == "timeout" {
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				}
				fmt.Fprint(w, tc.body)
			})}
			done := make(chan error, 1)
			go func() { done <- server.Serve(listener) }()
			t.Cleanup(func() {
				server.Close()
				if err := <-done; !errors.Is(err, http.ErrServerClosed) {
					t.Error(err)
				}
			})
			timeout := 3 * time.Second
			if tc.name == "timeout" {
				timeout = 300 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			var out bytes.Buffer
			err = requestMaintenance(ctx, root, tc.action, timeout, &out)
			if (err == nil) != tc.valid || !tc.valid && out.Len() != 0 || tc.valid && strings.TrimSpace(out.String()) != tc.body || calls.Load() != 1 {
				t.Fatalf("valid=%v err=%v bytes=%d calls=%d", tc.valid, err, out.Len(), calls.Load())
			}
		})
	}
}
