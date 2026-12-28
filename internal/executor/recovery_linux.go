package executor

import (
	"bytes"
	"context"

	"encoding/json"
	"errors"
	"fmt"

	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

const processOwnerFile = ".pg-process-owner"

type processOwner struct {
	Ref    ProcessRef
	Device uint64
	Inode  uint64
	Boot   string
}

func groupOwner(ref ProcessRef, group *os.Root) (processOwner, error) {
	info, err := group.Stat(".")
	if err != nil {
		return processOwner{}, err
	}
	identity, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return processOwner{}, ErrProcessUnverified
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return processOwner{}, err
	}
	return processOwner{Ref: ref, Device: identity.Dev, Inode: identity.Ino, Boot: string(bytes.TrimSpace(boot))}, nil
}

func persistProcessOwner(ref ProcessRef, process *preparedProcess) error {
	owner, err := groupOwner(ref, process.group)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(process.work, processOwnerFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	manifest, err := outputManifest(owner, process)
	if err != nil {
		return errors.Join(err, file.Close())
	}
	body, err := json.Marshal(manifest)
	if err != nil || len(body) > 4096 {
		return errors.Join(ErrProcessUnverified, err, file.Close())
	}
	_, writeErr := file.Write(body)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	dir, err := os.Open(process.work)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (p *LocalProcesses) recoverStop(ctx context.Context, ref ProcessRef) (ProcessSnapshot, contract.Delivery, error) {
	missing, delivery, err := p.stopRecoveredTask(ctx, ref)
	if err != nil {
		return ProcessSnapshot{}, delivery, err
	}
	// Local verification cannot undo an engine call. Preserve its delivery
	// without claiming release until the original group is confirmed empty.
	group, err := p.openOriginalGroup(ref)
	if err != nil {
		return ProcessSnapshot{}, delivery, err
	}
	defer group.Close()
	empty, err := groupEmpty(group)
	if err != nil {
		return ProcessSnapshot{}, delivery, err
	}
	if !empty {
		if err := ctx.Err(); err != nil {
			return ProcessSnapshot{}, delivery, err
		}
		if err := killGroup(group); err != nil {
			return ProcessSnapshot{}, contract.DispatchUnknown, err
		}
		poll := time.NewTicker(25 * time.Millisecond)
		defer poll.Stop()
		for !empty {
			select {
			case <-ctx.Done():
				return ProcessSnapshot{}, contract.DispatchUnknown, ctx.Err()
			case <-poll.C:
			}
			empty, err = groupEmpty(group)
			if err != nil {
				return ProcessSnapshot{}, contract.DispatchUnknown, err
			}
		}
	}
	state := ProcessSnapshot{Ref: ref, Exited: true, Reaped: true, ExitCodeUnknown: true}
	if missing {
		state.ExitError = contract.ErrImageUnavailable
	}
	return state, contract.Dispatched, nil
}

// ReleaseRecovered removes an empty original cgroup after its recovery receipt
// commits. It keeps the original workspace available for evidence inspection.
func (p *LocalProcesses) ReleaseRecovered(ref ProcessRef) error {
	group, err := p.openOriginalGroup(ref)
	if errors.Is(err, os.ErrNotExist) {
		// A missing mount must not look like a successfully removed group.
		groups, openErr := os.OpenRoot(p.cgroups)
		if openErr != nil {
			return errors.Join(ErrProcessUnverified, openErr)
		}
		defer groups.Close()
		if _, rootErr := groups.Stat("cgroup.controllers"); rootErr != nil {
			return errors.Join(ErrProcessUnverified, rootErr)
		}
		_, inspectErr := groups.Lstat(ref.Handle)
		if errors.Is(inspectErr, os.ErrNotExist) {
			return nil
		}
		return errors.Join(ErrProcessUnverified, inspectErr)
	}
	if err != nil {
		return err
	}
	defer group.Close()
	empty, err := groupEmpty(group)
	if err != nil || !empty {
		return errors.Join(ErrProcessUnverified, err)
	}
	return os.Remove(filepath.Join(p.cgroups, ref.Handle))
}

func (p *LocalProcesses) openOriginalGroup(ref ProcessRef) (*os.Root, error) {
	work, owner, err := p.originalWorkspace(ref)
	if err != nil {
		return nil, err
	}
	defer work.Close()
	if owner.Engine != "" && !released(work, p.workload, owner.Engine) {
		return nil, ErrProcessUnverified
	}
	return p.originalGroup(owner.processOwner)
}

func (p *LocalProcesses) originalGroup(owner processOwner) (*os.Root, error) {
	groups, err := os.OpenRoot(p.cgroups)
	if err != nil {
		return nil, err
	}
	defer groups.Close()
	group, err := groups.OpenRoot(owner.Ref.Handle)
	if err != nil {
		return nil, err
	}
	current, err := groupOwner(owner.Ref, group)
	if err != nil || current != owner {
		group.Close()
		return nil, errors.Join(ErrProcessUnverified, err)
	}
	return group, nil
}

func groupEmpty(group *os.Root) (bool, error) {
	events, err := group.ReadFile("cgroup.events")
	if err != nil {
		return false, fmt.Errorf("read original cgroup state: %w", err)
	}
	if bytes.HasPrefix(events, []byte("populated 0\n")) {
		return true, nil
	}
	if bytes.HasPrefix(events, []byte("populated 1\n")) {
		return false, nil
	}
	return false, errors.New("original cgroup populated state unavailable")
}

// CleanRecovered removes only a verified private workspace after its cgroup
// was released and the step outcome was committed. Legacy markers lack inode proof.
func (p *LocalProcesses) CleanRecovered(ref ProcessRef) error {
	if len(ref.Handle) != 35 || ref.Handle[:3] != "pg-" || filepath.Base(ref.Handle) != ref.Handle {
		return ErrProcessUnverified
	}
	base, err := os.OpenRoot(p.workspace)
	if err != nil {
		return err
	}
	defer base.Close()
	if _, err := base.Lstat(ref.Handle); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	work, owner, err := p.originalWorkspace(ref)
	if err != nil {
		return err
	}
	defer work.Close()
	if owner.Engine != "" && !released(work, p.workload, owner.Engine) {
		return ErrProcessUnverified
	}
	if owner.Work == (directoryIdentity{}) {
		return ErrProcessUnverified
	}
	if _, err := os.Stat(filepath.Join(p.cgroups, "cgroup.controllers")); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(p.cgroups, ref.Handle)); !errors.Is(err, os.ErrNotExist) {
		return ErrProcessUnverified
	}
	info, err := base.Lstat(ref.Handle)
	if err != nil {
		return err
	}
	id, err := directoryID(info)
	if err != nil || id != owner.Work {
		return ErrProcessUnverified
	}
	if err := base.RemoveAll(ref.Handle); err != nil {
		return err
	}
	p.mu.Lock()
	if item := p.items[ref.Handle]; item != nil && item.ref == ref {
		delete(p.items, ref.Handle)
	}
	p.mu.Unlock()
	return nil
}
