package main

import (
	"fmt"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDeploymentProbe verifies the status observed by the deployment worker.
func TestDeploymentProbe(t *testing.T) {
	probe := func(h http.Handler, path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if w.Code != want {
			t.Fatalf("%s: got %d, want %d", path, w.Code, want)
		}
		if path == "/readyz" && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("readiness response may be cached")
		}
	}
	mux := serviceProbes("v3_not_initialized", nil)
	probe(mux, "/healthz", 200)
	probe(mux, "/readyz", 503)
}

func TestConsoleProxyPort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site.yml")
	if err := os.WriteFile(path, []byte("port: 9182\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROVING_GROUND_CONFIG", path)
	t.Setenv("PROVING_GROUND_DATABASE_URL", "")
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", "no-database-required")
	for port, want := range map[int]string{config.ApplicationPort: "9182", 9183: "9183"} {
		proxy, err := config.ConsoleProxy(port)
		if err != nil || strings.Contains(proxy, "127.0.0.1:8095") || !strings.Contains(proxy, "listen 127.0.0.1:4287;") || !strings.Contains(proxy, "proxy_set_header Host 127.0.0.1:"+want+";") || !strings.Contains(proxy, "proxy_pass http://127.0.0.1:"+want+"/readyz;") {
			t.Fatal("unexpected proxy port", port, err)
		}
	}
	if _, err := config.ConsoleProxy(4287); err == nil {
		t.Fatal("proxy loop accepted")
	}
}

func TestStartupReservesPortBeforeDatabase(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { busy.Close() })
	port := busy.Addr().(*net.TCPAddr).Port
	dir := t.TempDir()
	path := filepath.Join(dir, "site.yml")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("port: %d\n", port)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROVING_GROUND_CONFIG", path)
	t.Setenv("PROVING_GROUND_CONSOLE_ORIGIN", "")
	// A malformed URL makes reaching the database boundary observable without any network calls.
	t.Setenv("PROVING_GROUND_DATABASE_URL", "postgres://%zz")
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", "startup-test")
	for _, arg := range []int{config.ApplicationPort, port} {
		if err := run(t.Context(), arg, dir, false); err == nil || !strings.Contains(err.Error(), "listen for platform API") {
			t.Fatalf("expected port conflict first, got %v", err)
		}
	}
	if err := busy.Close(); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), config.ApplicationPort, dir, false); err == nil || !strings.Contains(err.Error(), "invalid PostgreSQL URL") {
		t.Fatalf("expected invalid DSN after port released, got %v", err)
	}
	retry, err := net.Listen("tcp4", busy.Addr().String())
	if err != nil {
		t.Fatal("listener leaked after startup failure", err)
	}
	retry.Close()
}
