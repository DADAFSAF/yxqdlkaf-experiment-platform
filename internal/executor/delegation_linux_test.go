package executor

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestDelegationRejectsMarkerOnly(t *testing.T) {
	group := t.TempDir()
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(group, "cgroup.controllers"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(group, "pg-existing"), 0700); err != nil {
		t.Fatal(err)
	}
	pool, err := NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		engine, err := NewLocalProcesses(pool, workspace, group, 1, 1)
		if engine != nil || !errors.Is(err, contract.ErrEngineUnavailable) || !errors.Is(err, os.ErrNotExist) {
			t.Fatal("expected missing kernel controls", err)
		}
		entries, err := os.ReadDir(group)
		if err != nil || len(entries) != 2 || entries[1].Name() != "pg-existing" {
			t.Fatal("changed sibling or leaked probe", entries, err)
		}
	}
}

func TestDelegationConcurrentProbes(t *testing.T) {
	root := os.Getenv("PG_V3_TEST_CGROUP")
	if root == "" {
		t.Skip("requires a private delegated cgroup")
	}
	group, err := os.MkdirTemp(root, "check-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(group); err != nil {
			t.Error(err)
		}
	})
	const count = 4
	done := make(chan error, count)
	for range count {
		go func() { done <- checkDelegation(group) }()
	}
	for range count {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}
