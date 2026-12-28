package executor

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Old markers can still identify a group for stopping. They cannot authorize
// reading previously unpublished files without the declared outputs and directories.
type processManifest struct {
	processOwner
	Engine    string
	Work      directoryIdentity
	OutputDir directoryIdentity
	Outputs   map[string]bool
}

type directoryIdentity struct{ Device, Inode uint64 }

func directoryID(info os.FileInfo) (directoryIdentity, error) {
	id, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return directoryIdentity{}, ErrProcessUnverified
	}
	return directoryIdentity{Device: id.Dev, Inode: id.Ino}, nil
}

func outputManifest(owner processOwner, process *preparedProcess) (processManifest, error) {
	m := processManifest{processOwner: owner, Outputs: process.outputs}
	if process.target != nil {
		m.Engine = process.target.Digest()
	}
	for name, dest := range map[string]*directoryIdentity{process.work: &m.Work, filepath.Join(process.work, "outputs"): &m.OutputDir} {
		info, err := os.Lstat(name)
		if err != nil {
			return m, err
		}
		*dest, err = directoryID(info)
		if err != nil {
			return m, err
		}
	}
	return m, nil
}

func openPrivateDir(parent *os.Root, name string) (*os.Root, directoryIdentity, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, directoryIdentity{}, err
	}
	id, err := directoryID(info)
	if err != nil {
		return nil, id, err
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, id, err
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, id, errors.Join(ErrProcessUnverified, err)
	}
	return dir, id, nil
}

func (p *LocalProcesses) originalWorkspace(ref ProcessRef) (*os.Root, processManifest, error) {
	var m processManifest
	if len(ref.Handle) != 35 || ref.Handle[:3] != "pg-" {
		return nil, m, ErrProcessUnverified
	}
	if _, err := hex.DecodeString(ref.Handle[3:]); err != nil {
		return nil, m, ErrProcessUnverified
	}
	base, err := os.OpenRoot(p.workspace)
	if err != nil {
		return nil, m, err
	}
	defer base.Close()
	work, id, err := openPrivateDir(base, ref.Handle)
	if err != nil {
		return nil, m, errors.Join(ErrProcessUnverified, err)
	}
	f, err := openOutputFile(work, processOwnerFile)
	if err != nil {
		work.Close()
		return nil, m, errors.Join(ErrProcessUnverified, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, 4097))
	err = errors.Join(readErr, f.Close())
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &m) != nil || m.Ref != ref ||
		(m.Work != (directoryIdentity{}) && m.Work != id) {
		work.Close()
		return nil, m, errors.Join(ErrProcessUnverified, err)
	}
	return work, m, nil
}

// RecoveredOutputs is only used after Runtime finds a committed, successful
// exit receipt. It never searches other handles or starts a process.
type RecoveredOutputs struct{ Processes *LocalProcesses }

func (r RecoveredOutputs) OpenOutput(ctx context.Context, ref ProcessRef, name string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.Processes == nil || !safeWorkspaceFile(name) {
		return nil, ErrProcessUnverified
	}
	work, owner, err := r.Processes.originalWorkspace(ref)
	if err != nil {
		return nil, err
	}
	defer work.Close()
	if owner.Engine != "" && !released(work, r.Processes.workload, owner.Engine) {
		return nil, ErrProcessUnverified
	}
	if !owner.Outputs[name] || owner.Work == (directoryIdentity{}) {
		return nil, ErrProcessUnverified
	}
	group, err := r.Processes.originalGroup(owner.processOwner)
	if err != nil {
		return nil, err
	}
	defer group.Close()
	empty, err := groupEmpty(group)
	if err != nil || !empty {
		return nil, errors.Join(ErrProcessUnverified, err)
	}
	dir, id, err := openPrivateDir(work, "outputs")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if id != owner.OutputDir {
		return nil, ErrProcessUnverified
	}
	return openOutputFile(dir, name)
}
