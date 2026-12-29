package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
)

func TestToolInstallRefusesUnsupportedBeforeInspection(t *testing.T) {
	for _, tool := range []common.Tool{"", "K6", "k6 ", "../k6", "k6;echo", "pgbench", "pip", "mitmdump-replay", "docker", "kubectl"} {
		if result, err := checkToolInstall(tool, "", ""); err == nil || err.Error() != "unsupported tool" || result != "" {
			t.Errorf("tool %q: unexpected result %q, %v", tool, result, err)
		}
	}
	for _, tool := range []common.Tool{common.ToolPython, common.ToolToxiproxy, common.ToolHTTPTask} {
		if result, err := checkToolInstall(tool, "", ""); err == nil || !strings.Contains(err.Error(), "separately") || result != "" {
			t.Errorf("external prerequisite %q: %q, %v", tool, result, err)
		}
	}
}

func TestToolInstallExecutable(t *testing.T) {
	dir := t.TempDir()
	content := []byte("offline fixture, not an executable program")
	digest := fmt.Sprintf("%x", sha256.Sum256(content))
	for _, tool := range []common.Tool{common.ToolK6, common.ToolMitmdump} {
		checkInstallResult(t, tool, dir, "invalid", "")
		checkInstallResult(t, tool, filepath.Join(dir, "missing-dir"), digest, "")
		checkInstallResult(t, tool, dir, digest, "missing")
		path := filepath.Join(dir, string(tool))
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		if err := os.WriteFile(path, content, 0700); err != nil {
			t.Fatal(err)
		}
		checkInstallResult(t, tool, dir, digest, "reuse")
		checkInstallResult(t, tool, dir, strings.Repeat("1", 64), "")
		if runtime.GOOS != "windows" {
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
			checkInstallResult(t, tool, dir, digest, "")
		}
	}
}

func TestToolInstallPythonPackage(t *testing.T) {
	dir := t.TempDir()
	for _, tool := range []common.Tool{common.ToolPandas, common.ToolFaker, common.ToolNumPy, common.ToolDuckDB, common.ToolMitmproxy} {
		checkInstallResult(t, tool, dir, "latest", "")
		checkInstallResult(t, tool, dir, "1.2.3", "missing")
	}
	pkg := filepath.Join(dir, "faker")
	meta := filepath.Join(dir, "Faker-1.2.3.dist-info")
	for _, directory := range []string{pkg, meta} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(pkg, "__init__.py"), []byte("raise RuntimeError()"), 0600); err != nil {
		t.Fatal(err)
	}
	checkInstallResult(t, common.ToolFaker, dir, "1.2.3", "")
	for _, test := range []struct{ header, want string }{
		{"Name: other\nVersion: 1.2.3", ""},
		{"Name: Faker\nVersion: 2.0.0", ""},
		{"Name: Faker\nVersion: 1.2.3\nVersion: 1.2.3", ""},
		{"Name: Faker\nVersion: 1.2.3", "reuse"},
	} {
		if err := os.WriteFile(filepath.Join(meta, "METADATA"), []byte(test.header+"\n\n"), 0600); err != nil {
			t.Fatal(err)
		}
		checkInstallResult(t, common.ToolFaker, dir, "1.2.3", test.want)
	}
	checkInstallResult(t, common.ToolFaker, dir, "2.0.0", "")
	if err := os.Mkdir(filepath.Join(dir, "faker-2.0.0.dist-info"), 0700); err != nil {
		t.Fatal(err)
	}
	checkInstallResult(t, common.ToolFaker, dir, "1.2.3", "")
}

func checkInstallResult(t *testing.T, tool common.Tool, dir, expected, want string) {
	t.Helper()
	result, err := checkToolInstall(tool, dir, expected)
	if result != want || (err != nil) != (want == "") {
		t.Fatalf("check %s: got %q, %v, want %q", tool, result, err, want)
	}
}
