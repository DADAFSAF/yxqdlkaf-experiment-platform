package executor

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// LocalProcesses executes native tools in private cgroup v2 children. The caller
// must provide a private delegated cgroup and private workspace owned by Executor.
type LocalProcesses struct {
	workload     *contract.WorkloadTarget
	pool         *StartPool
	inspectSlots chan struct{}
	stopSlots    chan struct{}
	workspace    string
	cgroups      string
	mu           sync.RWMutex
	items        map[string]*localProcess
}

// NewLocalProcesses creates the Linux process executor. The two roots must be
// absolute deployment paths. Setup never modifies cgroups outside the given subtree.
func NewLocalProcesses(pool *StartPool, workspace, cgroups string, inspectCapacity, stopCapacity int) (*LocalProcesses, error) {
	if pool == nil || inspectCapacity <= 0 || stopCapacity <= 0 || !filepath.IsAbs(workspace) || !filepath.IsAbs(cgroups) || filepath.Clean(cgroups) == "/sys/fs/cgroup" {
		return nil, errors.New("local executor requires an absolute private workspace and a delegated cgroup subtree")
	}
	if _, err := os.Stat(filepath.Join(cgroups, "cgroup.controllers")); err != nil {
		return nil, fmt.Errorf("validate delegated cgroup v2 subtree: %w", err)
	}
	workspaceInfo, err := os.Stat(workspace)
	if err != nil {
		return nil, fmt.Errorf("inspect executor workspace: %w", err)
	}
	if !workspaceInfo.IsDir() || workspaceInfo.Mode().Perm()&0077 != 0 {
		return nil, errors.New("local executor workspace must be private")
	}
	return &LocalProcesses{pool: pool, inspectSlots: make(chan struct{}, inspectCapacity), stopSlots: make(chan struct{}, stopCapacity), workspace: workspace, cgroups: cgroups, items: make(map[string]*localProcess)}, nil
}

// Start checks the frozen executable digest before claiming a launch permit.
func (p *LocalProcesses) Start(ctx context.Context, call contract.StartCall, spec ProcessSpec) (contract.StartReceipt, error) {
	return p.start(ctx, call, spec, nil)
}

func (p *LocalProcesses) start(ctx context.Context, call contract.StartCall, spec ProcessSpec, target *contract.WorkloadTarget) (contract.StartReceipt, error) {
	var prepared *preparedProcess
	defer func() {
		if prepared != nil && !prepared.started {
			prepared.abandon()
		}
	}()
	software := contract.ToolRelease{Expected: spec.ExpectedVersion}
	receipt, err := p.pool.Start(ctx, call, func(ctx context.Context) (PreparedLaunch, error) {
		var binding struct {
			Mode        string `json:"execution_mode"`
			Environment string `json:"environment_sha256"`
			ToolSHA256  string `json:"tool_artifact_sha256"`
		}
		if err := json.Unmarshal(call.Intent.Binding, &binding); err != nil {
			return nil, fmt.Errorf("decode frozen process binding: %w", err)
		}
		if binding.ToolSHA256 == "" || binding.ToolSHA256 != spec.SHA256 {
			return nil, errors.New("provider executable digest differs from frozen process binding")
		}
		if target == nil && binding.Mode != "" && binding.Mode != "process" {
			return nil, ErrProcessUnverified
		}
		if target != nil && (binding.Mode != target.Mode || binding.Environment != target.Digest() ||
			len(spec.OutputFiles) == 0 || spec.StopFile != "" || spec.ReadinessOutput != "") {
			return nil, ErrProcessUnverified
		}
		var err error
		prepared, err = p.prepareTarget(ctx, call.Intent, spec, target)
		if err != nil {
			return nil, err
		}
		// Read metadata from the private, SHA-verified copy, never the
		// mutable source or the deployment host's PATH.
		software.ArtifactSHA256 = spec.SHA256
		if spec.ExpectedVersion != "" {
			info, readErr := buildinfo.ReadFile(filepath.Join(prepared.work, "tool"))
			if readErr == nil && info.Main.Version != "" && info.Main.Version != "(devel)" {
				software.Observed, software.Source = info.Main.Version, "go_build_info"
				if strings.TrimPrefix(software.Observed, "v") != strings.TrimPrefix(software.Expected, "v") {
					return nil, contract.ErrToolMismatch
				}
			}
		}
		return func(ctx context.Context) (LaunchResult, error) {
			if target != nil {
				return p.launchTask(ctx, call, prepared)
			}
			return p.launch(ctx, call, prepared)
		}, nil
	})
	receipt.Software = software
	return receipt, err
}

// Inspect returns original-operation facts. A missing in-memory handle, including
// after restart, is an unknown process and must be reconciled by the caller.
func (p *LocalProcesses) Inspect(ref ProcessRef) (ProcessSnapshot, error) {
	process, err := p.find(ref)
	if err != nil {
		return ProcessSnapshot{}, err
	}
	process.mu.Lock()
	defer process.mu.Unlock()
	state := process.snapshot
	// Keep the original workspace pinned through Lstat. Reaping and
	// ReleaseOutputs use this lock to retire the same directory.
	if name := process.readinessOutput; name != "" && !state.Exited && !state.Reaped {
		// A private workspace and a declared regular file are required. Do not
		// open or publish the body until the original process has been reaped.
		root, err := os.OpenRoot(process.work)
		if err != nil {
			return ProcessSnapshot{}, err
		}
		defer root.Close()
		info, err := root.Lstat(filepath.Join("outputs", name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return ProcessSnapshot{}, err
		}
		state.OutputPresent = err == nil && info.Mode().IsRegular()
	}
	return state, nil
}

// Stop requests termination through the original private cgroup and waits for
// process and descendant cleanup. A timed-out waiter is not stop confirmation.
func (p *LocalProcesses) Stop(ctx context.Context, ref ProcessRef) (ProcessSnapshot, error) {
	state, _, err := p.stop(ctx, ref)
	return state, err
}

func (p *LocalProcesses) stop(ctx context.Context, ref ProcessRef) (ProcessSnapshot, contract.Delivery, error) {
	process, err := p.find(ref)
	if err != nil {
		return ProcessSnapshot{}, contract.NotDispatched, err
	}
	if err := ctx.Err(); err != nil {
		return ProcessSnapshot{}, contract.NotDispatched, err
	}
	if err := process.kill(); err != nil {
		return ProcessSnapshot{}, contract.DispatchUnknown, err
	}
	select {
	case <-process.done:
		state, err := p.Inspect(ref)
		return state, contract.Dispatched, err
	case <-ctx.Done():
		state, err := p.Inspect(ref)
		return state, contract.Dispatched, errors.Join(ctx.Err(), err)
	}
}

// RawLogs returns bounded native tool output for Provider-side processing.
func (p *LocalProcesses) RawLogs(ref ProcessRef) (stdout, stderr []byte, truncated bool, err error) {
	process, err := p.find(ref)
	if err != nil {
		return nil, nil, false, err
	}
	stdout, outCut := process.stdout.read()
	stderr, errCut := process.stderr.read()
	return stdout, stderr, outCut || errCut, nil
}

func (p *LocalProcesses) find(ref ProcessRef) (*localProcess, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	process := p.items[ref.Handle]
	if process == nil || process.ref != ref {
		return nil, ErrProcessUnverified
	}
	return process, nil
}

type preparedProcess struct {
	target          *contract.WorkloadTarget
	cancel          context.CancelFunc
	metrics         io.WriteCloser
	stopFile        string
	readinessOutput string
	outputs         map[string]bool
	id              string
	work            string
	groupPath       string
	ownsGroup       bool
	group           *os.Root
	cmd             *exec.Cmd
	stdout, stderr  *boundedOutput
	started         bool
}

func (p *LocalProcesses) prepareTarget(ctx context.Context, intent contract.OperationIntent, spec ProcessSpec, target *contract.WorkloadTarget) (_ *preparedProcess, err error) {
	if !filepath.IsAbs(spec.Executable) || spec.MaxExecutableBytes <= 0 || spec.MaxExecutableBytes == math.MaxInt64 || spec.MaxLogBytes <= 0 {
		return nil, errors.New("invalid native executable or configured limits")
	}
	expected, err := hex.DecodeString(spec.SHA256)
	if err != nil || len(expected) != sha256.Size {
		return nil, errors.New("native executable requires a valid frozen SHA-256")
	}
	var id [16]byte
	rand.Read(id[:])
	key := "pg-" + hex.EncodeToString(id[:])
	prepared := &preparedProcess{target: target, id: key, work: filepath.Join(p.workspace, key), groupPath: filepath.Join(p.cgroups, key)}
	if err := os.Mkdir(prepared.work, 0700); err != nil {
		return nil, fmt.Errorf("allocate process workspace: %w", err)
	}
	defer func() {
		if err != nil {
			prepared.abandon()
		}
	}()
	prepared.outputs, err = prepareWorkspaceFiles(prepared.work, spec)
	if err != nil {
		return nil, err
	}
	if spec.StopFile != "" {
		if !safeWorkspaceFile(spec.StopFile) || spec.StopFile == processOwnerFile || spec.StopFile == "tool" || spec.StopFile == "outputs" {
			return nil, errors.New("invalid cooperative stop file")
		}
		prepared.stopFile = spec.StopFile
	}
	if spec.ReadinessOutput != "" {
		if !prepared.outputs[spec.ReadinessOutput] {
			return nil, errors.New("undeclared readiness output")
		}
		prepared.readinessOutput = spec.ReadinessOutput
	}
	if err := stageProcessInputs(ctx, prepared.work, spec.InputFiles); err != nil {
		return nil, err
	}
	executable := filepath.Join(prepared.work, "tool")
	if err := copyExecutable(ctx, spec.Executable, executable, expected, spec.MaxExecutableBytes); err != nil {
		return nil, err
	}
	if err := os.Mkdir(prepared.groupPath, 0700); err != nil {
		return nil, fmt.Errorf("%w: allocate process cgroup: %w", contract.ErrEngineUnavailable, err)
	}
	prepared.ownsGroup = true
	prepared.group, err = os.OpenRoot(prepared.groupPath)
	if err != nil {
		return nil, fmt.Errorf("%w: open private process cgroup: %w", contract.ErrEngineUnavailable, err)
	}
	if len(prepared.outputs) != 0 {
		ref := ProcessRef{RunID: intent.RunID, AttemptID: intent.AttemptID, OperationID: intent.OperationID, Handle: prepared.id}
		if err := persistProcessOwner(ref, prepared); err != nil {
			return nil, fmt.Errorf("persist original process ownership: %w", err)
		}
	}
	prepared.stdout = &boundedOutput{limit: spec.MaxLogBytes}
	prepared.stderr = &boundedOutput{limit: spec.MaxLogBytes}
	prepared.cmd = exec.Command(executable, spec.Arguments...)
	prepared.cmd.Dir = prepared.work
	prepared.cmd.Env = append([]string{}, spec.Environment...)
	prepared.cmd.Stdout, prepared.cmd.Stderr = prepared.stdout, prepared.stderr
	if spec.Metrics != nil {
		prepared.cmd.Stdout = spec.Metrics
		prepared.metrics = spec.Metrics
	}
	prepared.cmd.WaitDelay = time.Second
	return prepared, nil
}

func (p *LocalProcesses) launch(ctx context.Context, call contract.StartCall, process *preparedProcess) (LaunchResult, error) {
	ref := ProcessRef{RunID: call.Intent.RunID, AttemptID: call.Intent.AttemptID, OperationID: call.Intent.OperationID, Handle: process.id}
	groupFD, err := process.group.Open(".")
	if err != nil {
		return LaunchResult{Delivery: contract.NotDispatched}, fmt.Errorf("%w: open private cgroup descriptor: %w", contract.ErrEngineUnavailable, err)
	}
	defer groupFD.Close()
	process.cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(groupFD.Fd())}
	select {
	case <-ctx.Done():
		return LaunchResult{Delivery: contract.NotDispatched}, ctx.Err()
	case <-call.Permit.Done():
		return LaunchResult{Delivery: contract.NotDispatched}, errors.New("executor launch withdrawn at process boundary")
	default:
	}
	start := process.cmd.Start
	if boundary, ok := call.Permit.(contract.LaunchBoundary); ok {
		start = func() error { return boundary.LaunchAtBoundary(ctx, call.Identity(), process.cmd.Start) }
	}
	if err := start(); err != nil {
		return LaunchResult{Delivery: contract.NotDispatched}, fmt.Errorf("%w: start verified executable: %w", contract.ErrToolUnavailable, err)
	}
	process.started = true
	live := &localProcess{ref: ref, snapshot: ProcessSnapshot{Ref: ref, ExitCode: -1}, done: make(chan struct{}),
		preparedProcess: process}
	p.mu.Lock()
	p.items[ref.Handle] = live
	p.mu.Unlock()
	timer := time.AfterFunc(time.Until(call.Intent.Deadline), func() { _ = live.kill() })
	go live.reap(timer)
	return LaunchResult{Delivery: contract.Dispatched, Handle: ref.Handle, LocalDone: live.done}, nil
}

func (p *preparedProcess) abandon() {
	if p.group != nil {
		_ = p.group.Close()
	}
	if p.ownsGroup {
		_ = os.Remove(p.groupPath)
	}
	_ = os.RemoveAll(p.work)
}

type localProcess struct {
	outputReaders   int
	outputsReleased bool
	*preparedProcess
	mu       sync.Mutex
	ref      ProcessRef
	snapshot ProcessSnapshot
	done     chan struct{}
}

func (p *localProcess) kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.snapshot.Reaped {
		return nil
	}
	if p.cancel != nil {
		p.cancel()
		return nil
	}
	return killGroup(p.group)
}

func (p *localProcess) reap(timer *time.Timer) {
	waitErr := p.cmd.Wait()
	timer.Stop()
	p.finish(p.cmd.ProcessState.ExitCode(), waitErr)
}

func (p *localProcess) finish(code int, waitErr error) {
	if p.metrics != nil {
		waitErr = errors.Join(waitErr, p.metrics.Close())
	}
	p.mu.Lock()
	p.snapshot.Exited = true
	p.snapshot.ExitCode = code
	p.snapshot.ExitCodeUnknown = code < 0 && p.target != nil
	p.snapshot.ExitError = waitErr
	p.mu.Unlock()

	for {
		p.mu.Lock()
		err := p.cleanup()
		p.snapshot.CleanupError = err
		if err == nil {
			p.snapshot.Reaped = true
			close(p.done)
		}
		p.mu.Unlock()
		if err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (p *localProcess) cleanup() error {
	// After the tool leader exits, any remaining children belong to the same
	// private cgroup. Killing and checking that group's population avoids PID reuse.
	err := killGroup(p.group)
	if err != nil {
		return err
	}
	events, err := p.group.ReadFile("cgroup.events")
	if err != nil {
		return fmt.Errorf("read process cgroup state: %w", err)
	}
	if !bytes.HasPrefix(events, []byte("populated 0\n")) {
		return errors.New("process cgroup still populated")
	}
	if len(p.outputs) == 0 {
		if err := os.RemoveAll(p.work); err != nil {
			return fmt.Errorf("remove process workspace: %w", err)
		}
	} else if err := os.Remove(filepath.Join(p.work, "tool")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove reaped executable: %w", err)
	}
	if len(p.outputs) == 0 {
		if err := os.Remove(p.groupPath); err != nil {
			return fmt.Errorf("remove empty process cgroup: %w", err)
		}
	}
	_ = p.group.Close()
	return nil
}

func killGroup(group *os.Root) error {
	file, err := group.OpenFile("cgroup.kill", os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("open original cgroup termination control: %w", err)
	}
	_, err = file.WriteString("1")
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("request original cgroup termination: %w", err)
	}
	return nil
}

func copyExecutable(ctx context.Context, source, target string, expected []byte, limit int64) error {
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("%w: open deployed executable: %w", contract.ErrToolUnavailable, err)
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.Join(contract.ErrToolUnavailable, errors.New("deployed executable is not a regular file"), err)
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0500)
	if err != nil {
		return fmt.Errorf("create verified executable copy: %w", err)
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(executableReader{ctx: ctx, reader: in}, limit+1))
	if err := errors.Join(err, out.Close()); err != nil {
		return fmt.Errorf("%w: copy deployed executable: %w", contract.ErrToolUnavailable, err)
	}
	if n > limit || !bytes.Equal(expected, hash.Sum(nil)) {
		return fmt.Errorf("%w: actual executable differs from its frozen size limit or SHA-256", contract.ErrToolMismatch)
	}
	return nil
}

type executableReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r executableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

type boundedOutput struct {
	mu        sync.Mutex
	bytes     []byte
	limit     int
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(len(p), b.limit-len(b.bytes))
	b.bytes = append(b.bytes, p[:n]...)
	b.truncated = b.truncated || n < len(p)
	return len(p), nil
}

func (b *boundedOutput) read() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.bytes), b.truncated
}

func (p *LocalProcesses) WithdrawReservation(call contract.StartCall, token string) error {
	return p.pool.WithdrawReservation(call, token)
}
