package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestVerifiedToolFailureReasons(t *testing.T) {
	root := t.TempDir()
	source, target := filepath.Join(root, "tool"), filepath.Join(root, "verified")
	if err := copyExecutable(t.Context(), source, target, nil, 100); !errors.Is(err, contract.ErrToolUnavailable) {
		t.Fatalf("absent: %v", err)
	}
	if err := os.WriteFile(source, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyExecutable(t.Context(), source, target, make([]byte, 32), 100); !errors.Is(err, contract.ErrToolMismatch) {
		t.Fatalf("digest: %v", err)
	}
}

func TestLocalProcessVerifiedStartAndStop(t *testing.T) {
	cgroup := os.Getenv("PG_V3_TEST_CGROUP")
	if cgroup == "" {
		t.Skip("set PG_V3_TEST_CGROUP to a private delegated cgroup")
	}
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	pool, err := NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := NewLocalProcesses(pool, workspace, cgroup, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	call := contract.StartCall{RequestID: "request", Intent: contract.OperationIntent{
		RunID: "run", AttemptID: "attempt", OperationID: "operation", Deadline: deadline,
	}, Permit: testNativePermit{deadline: deadline}}
	path := "/bin/sleep"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	call.Intent.Binding = []byte(`{"tool_artifact_sha256":"` + hex.EncodeToString(sum[:]) + `"}`)
	spec := ProcessSpec{Executable: path, SHA256: strings.Repeat("a", 64), Arguments: []string{"10"},
		MaxExecutableBytes: int64(len(data)), MaxLogBytes: 128}
	invalid, err := executor.Start(t.Context(), call, spec)
	if err == nil || invalid.Delivery != contract.NotDispatched {
		t.Fatalf("digest mismatch allowed launch: %+v, %v", invalid, err)
	}
	entries, err := os.ReadDir(workspace)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed preparation leaked workspaces: %v, %v", entries, err)
	}

	spec.SHA256 = hex.EncodeToString(sum[:])
	receipt, err := executor.Start(t.Context(), call, spec)
	if err != nil || receipt.Delivery != contract.Dispatched || receipt.Handle == "" {
		t.Fatalf("native start failed: %+v, %v", receipt, err)
	}
	ref := ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "operation", Handle: receipt.Handle}
	wrong := ref
	wrong.OperationID = "different"
	if _, err := executor.Stop(t.Context(), wrong); !errors.Is(err, ErrProcessUnverified) {
		t.Fatalf("wrong original operation accepted: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	state, err := executor.Stop(ctx, ref)
	if err != nil || !state.Exited || !state.Reaped {
		t.Fatalf("stop did not verify process and cgroup reclamation: %+v, %v", state, err)
	}
	again, err := executor.Stop(ctx, ref)
	if err != nil || !again.Reaped {
		t.Fatalf("repeat stop: %+v, %v", again, err)
	}
}

type testNativePermit struct{ deadline time.Time }

func (p testNativePermit) Deadline() time.Time                               { return p.deadline }
func (testNativePermit) Done() <-chan struct{}                               { return nil }
func (testNativePermit) Check(context.Context, contract.StartIdentity) error { return nil }
func (testNativePermit) Claim(context.Context, contract.StartIdentity) error { return nil }

func TestLocalProcessStopsDescendants(t *testing.T) {
	cgroup := os.Getenv("PG_V3_TEST_CGROUP")
	if cgroup == "" {
		t.Skip("set PG_V3_TEST_CGROUP to a private delegated cgroup")
	}
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	pool, err := NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	executor, err := NewLocalProcesses(pool, workspace, cgroup, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	configured := "/bin/sh"
	body, err := os.ReadFile(configured)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(body)
	deadline := time.Now().Add(15 * time.Second)
	call := contract.StartCall{RequestID: "request", Intent: contract.OperationIntent{
		RunID: "run", AttemptID: "attempt", OperationID: "op-with-child", Deadline: deadline,
		Binding: []byte(`{"tool_artifact_sha256":"` + hex.EncodeToString(hash[:]) + `"}`),
	}, Permit: testNativePermit{deadline: deadline}}
	receipt, err := executor.Start(t.Context(), call, ProcessSpec{
		Executable: configured, SHA256: hex.EncodeToString(hash[:]),
		Arguments: []string{"-c", "/bin/sleep 10 & wait"}, MaxExecutableBytes: int64(len(body)), MaxLogBytes: 128,
	})
	if err != nil {
		t.Fatal(err)
	}
	ref := ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op-with-child", Handle: receipt.Handle}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = executor.Stop(ctx, ref)
	})
	group := filepath.Join(cgroup, ref.Handle)
	for {
		procs, err := os.ReadFile(filepath.Join(group, "cgroup.procs"))
		if err != nil {
			t.Fatal(err)
		}
		if len(strings.Fields(string(procs))) >= 2 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("did not observe native descendant in original cgroup")
		case <-time.After(10 * time.Millisecond):
		}
	}
	state, err := executor.Stop(ctx, ref)
	if err != nil || !state.Reaped {
		t.Fatalf("descendant stop not confirmed: %+v, %v", state, err)
	}
	if _, err := os.Stat(group); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty cgroup left after reaping: %v", err)
	}
}
