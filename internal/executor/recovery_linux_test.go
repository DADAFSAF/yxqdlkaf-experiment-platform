package executor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseRecoveredRequiresVisibleCgroupRoot(t *testing.T) {
	p := &LocalProcesses{workspace: t.TempDir(), cgroups: filepath.Join(t.TempDir(), "delegated")}
	ref := ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op", Handle: "pg-" + strings.Repeat("a", 32)}
	unverified := func() {
		t.Helper()
		if err := p.ReleaseRecovered(ref); !errors.Is(err, ErrProcessUnverified) {
			t.Fatalf("expected unverified release, got %v", err)
		}
	}
	unverified()
	if err := os.Mkdir(p.cgroups, 0700); err != nil {
		t.Fatal(err)
	}
	unverified()
	if err := os.WriteFile(filepath.Join(p.cgroups, "cgroup.controllers"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.ReleaseRecovered(ref); err != nil {
		t.Fatalf("already removed: %v", err)
	}
	if err := os.Mkdir(filepath.Join(p.cgroups, ref.Handle), 0700); err != nil {
		t.Fatal(err)
	}
	unverified()
}
