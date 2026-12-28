package executor

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// WorkloadProcesses binds one deployment target via LocalProcesses.BindWorkload.
type WorkloadProcesses struct {
	*LocalProcesses
	target contract.WorkloadTarget
}

// BindWorkload is called during bootstrap, before admission opens.
func (p *LocalProcesses) BindWorkload(target contract.WorkloadTarget) (*WorkloadProcesses, error) {
	if err := target.Validate(); err != nil {
		return nil, err
	}
	if p.workload != nil && *p.workload != target {
		return nil, errors.New("conflicting workload registration")
	}
	p.workload = &target
	return &WorkloadProcesses{p, target}, nil
}

func (p *WorkloadProcesses) Start(ctx context.Context, call contract.StartCall, spec ProcessSpec) (contract.StartReceipt, error) {
	return p.start(ctx, call, spec, &p.target)
}

const taskID = ".pg-engine-id"
const taskImageFailure = ".pg-engine-image-unavailable"
const taskRemoving = ".pg-engine-removing"
const taskReleased = ".pg-engine-released"

// Engine records must be independent, bounded files. A path under the
// workspace may still alias a file written by the tool in outputs/.
func readTaskRecord(work *os.Root, key string) ([]byte, error) {
	f, err := openOutputFile(work, key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, errors.Join(ErrProcessUnverified, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, errors.Join(ErrProcessUnverified, err)
	}
	const maxRecord = 128 // longest engine UID, also covers the binding digest
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || info.Mode().Perm()&0077 != 0 || info.Size() < 1 || info.Size() > maxRecord {
		return nil, ErrProcessUnverified
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRecord+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errors.Join(ErrProcessUnverified, err)
	}
	return data, nil
}

func recordTask(work *os.Root, key, value string) error {
	f, err := work.OpenFile(key, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	dir, err := work.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Recovery accepts an image failure only for the same immutable engine ID.
func imageFailure(work *os.Root, uid string) (bool, error) {
	b, err := readTaskRecord(work, taskImageFailure)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || string(b) != uid {
		return false, errors.Join(ErrProcessUnverified, err)
	}
	return true, nil
}

// A local release marker is useful only for the original registration.
// Use the same engine-specific ID check before control, output and cleanup.
func originalEngineID(work *os.Root, target *contract.WorkloadTarget, digest string) ([]byte, error) {
	if target == nil || target.Digest() != digest {
		return nil, ErrProcessUnverified
	}
	id, err := readTaskRecord(work, taskID)
	if err != nil || !engineID.Match(id) || target.Mode == "docker" && !dockerID.Match(id) {
		return nil, ErrProcessUnverified
	}
	return id, nil
}

func released(work *os.Root, target *contract.WorkloadTarget, digest string) bool {
	b, err := readTaskRecord(work, taskReleased)
	if err != nil || string(b) != digest {
		return false
	}
	id, err := originalEngineID(work, target, digest)
	if err != nil {
		return false
	}
	removing, err := readTaskRecord(work, taskRemoving)
	if err != nil || string(removing) != string(id) {
		return false
	}
	_, err = imageFailure(work, string(id))
	return err == nil
}

// Save the known cause before deleting the only remote evidence. A restart
// between foreground deletion and receipt persistence can then recover it.
func (t *engineTask) finishWorkload(ctx context.Context, work *os.Root, missing bool) error {
	known, err := imageFailure(work, t.uid)
	if err != nil || known && !missing {
		return errors.Join(ErrProcessUnverified, err)
	}
	if missing && !known {
		if err := recordTask(work, taskImageFailure, t.uid); err != nil {
			return err
		}
	}
	if err := t.remove(ctx, work); err != nil {
		return err
	}
	if !released(work, &t.target, t.target.Digest()) {
		return recordTask(work, taskReleased, t.target.Digest())
	}
	return nil
}

func (p *LocalProcesses) launchTask(ctx context.Context, call contract.StartCall, proc *preparedProcess) (LaunchResult, error) {
	refused := LaunchResult{Delivery: contract.NotDispatched}
	socket, err := os.Stat(proc.target.Socket)
	if err != nil || socket.Mode()&os.ModeSocket == 0 {
		return refused, errors.Join(contract.ErrEngineUnavailable, ErrProcessUnverified, err)
	}
	root, err := os.OpenRoot(proc.work)
	if err != nil {
		return refused, err
	}
	defer root.Close()
	for _, key := range []string{taskID, taskRemoving, taskReleased, taskImageFailure} {
		if _, err := root.Lstat(key); !errors.Is(err, os.ErrNotExist) {
			return refused, ErrProcessUnverified
		}
	}
	task := engineTask{target: *proc.target, name: proc.id}
	attempted := false
	task.boundary = func(sendBytes func() error) error {
		write := func() error { attempted = true; proc.started = true; return sendBytes() }
		if gate, ok := call.Permit.(contract.LaunchBoundary); ok {
			return gate.LaunchAtBoundary(ctx, call.Identity(), write)
		}
		select {
		case <-call.Permit.Done():
			return context.Canceled
		case <-ctx.Done():
			return ctx.Err()
		default:
			return write()
		}
	}
	send := func() error {
		seconds := int64(time.Until(call.Intent.Deadline) / time.Second)
		if seconds < 1 {
			return context.DeadlineExceeded
		}
		proc.started = task.target.Mode == "docker" // allocation can leave a stopped container
		if err := task.create(ctx, proc, seconds); err != nil {
			if errors.Is(err, contract.ErrImageUnavailable) || errors.Is(err, contract.ErrNamespaceUnavailable) || errors.Is(err, contract.ErrEngineUnavailable) {
				proc.started = false
			}
			return err
		}
		if err := recordTask(root, taskID, task.uid); err != nil {
			return err
		}
		if task.target.Mode == "docker" {
			if !time.Now().Before(call.Intent.Deadline) {
				return context.DeadlineExceeded
			}
			_, err := task.request(ctx, "POST", task.resource()+"/start", nil, nil)
			return err
		}
		return nil
	}
	err = send()
	task.boundary = nil
	if err != nil {
		if !proc.started {
			return refused, err
		}
		// Never drop a workspace on an ambiguous send.
		if data, e := readTaskRecord(root, taskID); e == nil && string(data) == task.uid {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if task.remove(cleanup, root) == nil {
				proc.abandon()
				if !attempted {
					return refused, err
				}
				return LaunchResult{Delivery: contract.DispatchUnknown}, err
			}
		}
		_ = proc.group.Close()
		return LaunchResult{Delivery: contract.DispatchUnknown}, err
	}
	ref := ProcessRef{RunID: call.Intent.RunID, AttemptID: call.Intent.AttemptID, OperationID: call.Intent.OperationID, Handle: proc.id}
	run, cancel := context.WithDeadline(context.Background(), call.Intent.Deadline)
	proc.cancel = cancel
	live := &localProcess{preparedProcess: proc, ref: ref, snapshot: ProcessSnapshot{Ref: ref, ExitCode: -1}, done: make(chan struct{})}
	p.mu.Lock()
	p.items[proc.id] = live
	p.mu.Unlock()
	go live.watch(run, task)
	return LaunchResult{Delivery: contract.Dispatched, Handle: proc.id, LocalDone: live.done}, nil
}

func (p *localProcess) watch(ctx context.Context, t engineTask) {
	defer p.cancel()
	code := -1
	var cause error
	streamed := false
	for ctx.Err() == nil {
		status, path, done, err := t.status(ctx)
		if errors.Is(err, contract.ErrImageUnavailable) {
			cause = err
			break
		}
		if err == nil && path != "" && !streamed {
			streamed = true
			stdout := p.cmd.Stdout
			// Pod logs combine both streams. Retain a bounded copy for
			// provider diagnostics when the metric pipe consumes stdout.
			if t.target.Mode == "k8s" && p.metrics != nil {
				stdout = io.MultiWriter(stdout, p.stdout)
			}
			cause = t.logs(ctx, path, stdout, p.cmd.Stderr)
			if cause != nil {
				break
			}
		}
		if err == nil && done {
			code = status
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	if code < 0 && cause == nil {
		cause = ctx.Err()
	}
	for {
		attempt, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		root, err := os.OpenRoot(p.work)
		if err == nil {
			err = t.finishWorkload(attempt, root, errors.Is(cause, contract.ErrImageUnavailable))
			root.Close()
		}
		cancel()
		if err == nil {
			break
		}
		p.mu.Lock()
		p.snapshot.CleanupError = err
		p.mu.Unlock()
		time.Sleep(time.Second)
	}
	p.finish(code, cause)
}

func (p *LocalProcesses) stopRecoveredTask(ctx context.Context, ref ProcessRef) (bool, contract.Delivery, error) {
	work, m, err := p.originalWorkspace(ref)
	if err != nil {
		return false, contract.NotDispatched, err
	}
	defer work.Close()
	if m.Engine == "" {
		return false, contract.NotDispatched, nil
	}
	id, err := originalEngineID(work, p.workload, m.Engine)
	if err != nil {
		return false, contract.NotDispatched, err
	}
	missing, err := imageFailure(work, string(id))
	if err != nil {
		return false, contract.NotDispatched, err
	}
	if _, err := work.Lstat(taskReleased); !errors.Is(err, os.ErrNotExist) {
		if err != nil || !released(work, p.workload, m.Engine) {
			return false, contract.NotDispatched, errors.Join(ErrProcessUnverified, err)
		}
		return missing, contract.NotDispatched, nil
	}
	group, err := p.originalGroup(m.processOwner)
	if err != nil {
		return false, contract.NotDispatched, err
	}
	group.Close()
	t := engineTask{target: *p.workload, name: ref.Handle, uid: string(id)}
	if err := t.finishWorkload(ctx, work, missing); err != nil {
		return false, contract.DispatchUnknown, err
	}
	return missing, contract.Dispatched, nil
}
