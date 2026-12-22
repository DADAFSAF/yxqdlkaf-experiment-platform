package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// OpenOutput opens a declared tool output only after the complete cgroup has
// stopped. It rejects symlinks and keeps the output workspace pinned until Close.
func (p *LocalProcesses) OpenOutput(ctx context.Context, ref ProcessRef, name string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	process, err := p.find(ref)
	if err != nil {
		return nil, err
	}
	process.mu.Lock()
	defer process.mu.Unlock()
	if !process.snapshot.Reaped || process.outputsReleased || !process.outputs[name] {
		return nil, errors.New("original process output is unavailable")
	}

	root, err := os.OpenRoot(filepath.Join(process.work, "outputs"))
	if err != nil {
		return nil, fmt.Errorf("open original process output directory: %w", err)
	}
	defer root.Close()
	file, err := openOutputFile(root, name)
	if err != nil {
		return nil, err
	}
	process.outputReaders++
	return &processOutput{ReadCloser: file, release: func() {
		process.mu.Lock()
		defer process.mu.Unlock()
		process.outputReaders--
	}}, nil
}

func openOutputFile(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("inspect declared process output: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("declared process output is not a regular file")
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open declared process output: %w", err)
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		file.Close()
		return nil, errors.Join(errors.New("declared process output identity changed"), err)
	}
	return file, nil
}

// ReleaseOutputs removes a completed operation's private workspace after its
// caller confirms publication or decides the outputs are no longer needed.
func (p *LocalProcesses) ReleaseOutputs(ref ProcessRef) error {
	process, err := p.find(ref)
	if err != nil {
		return err
	}
	process.mu.Lock()
	defer process.mu.Unlock()
	if !process.snapshot.Reaped || process.outputReaders > 0 {
		return errors.New("process output workspace is still in use")
	}
	if process.outputsReleased || len(process.outputs) == 0 {
		return nil
	}
	if err := os.Remove(process.groupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("release original process cgroup: %w", err)
	}
	if err := os.RemoveAll(process.work); err != nil {
		return fmt.Errorf("release original process outputs: %w", err)
	}
	process.outputsReleased = true
	return nil
}

type processOutput struct {
	io.ReadCloser
	release func()
	once    sync.Once
	err     error
}

func (r *processOutput) Close() error {
	r.once.Do(func() { r.err = r.ReadCloser.Close(); r.release() })
	return r.err
}

func prepareWorkspaceFiles(work string, spec ProcessSpec) (map[string]bool, error) {
	for name, body := range spec.SupportFiles {
		if !safeWorkspaceFile(name) || name == "tool" || name == "outputs" || name == processOwnerFile {
			return nil, errors.New("invalid tool support filename")
		}
		if err := os.WriteFile(filepath.Join(work, name), body, 0400); err != nil {
			return nil, fmt.Errorf("stage tool support file: %w", err)
		}
	}
	outputs := make(map[string]bool, len(spec.OutputFiles))
	for _, name := range spec.OutputFiles {
		if !safeWorkspaceFile(name) || outputs[name] {
			return nil, errors.New("invalid or repeated tool output filename")
		}
		outputs[name] = true
	}
	if len(outputs) > 0 {
		if err := os.Mkdir(filepath.Join(work, "outputs"), 0700); err != nil {
			return nil, fmt.Errorf("create private tool output directory: %w", err)
		}
	}
	return outputs, nil
}

func safeWorkspaceFile(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	return filepath.Base(name) == name
}

func stageProcessInputs(ctx context.Context, work string, inputs []InputFile) error {
	for _, input := range inputs {
		if !safeWorkspaceFile(input.Name) || input.Name == "tool" || input.Name == "outputs" || input.Name == processOwnerFile ||
			input.Open == nil || input.MaxBytes <= 0 || input.MaxBytes == math.MaxInt64 {
			return errors.New("invalid process input file specification")
		}
		if err := stageProcessInput(ctx, work, input); err != nil {
			return err
		}
	}
	return nil
}

func stageProcessInput(ctx context.Context, work string, input InputFile) error {
	source, err := input.Open(ctx)
	if err != nil {
		return fmt.Errorf("verify original process input: %w", err)
	}
	target, err := os.OpenFile(filepath.Join(work, input.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
	if err != nil {
		source.Close()
		return fmt.Errorf("create isolated process input: %w", err)
	}
	n, copyErr := io.Copy(target, io.LimitReader(executableReader{ctx: ctx, reader: source}, input.MaxBytes+1))
	if err := errors.Join(copyErr, target.Close(), source.Close()); err != nil {
		return fmt.Errorf("copy verified process input: %w", err)
	}
	if n > input.MaxBytes {
		return errors.New("verified process input exceeds frozen size limit")
	}
	return nil
}

// RetireAttempt drops the executor's strong references after durable step
// completion. Queries after this point use the receipt ledger.
func (p *LocalProcesses) RetireAttempt(run, attempt string) {
	if p == nil || run == "" || attempt == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, item := range p.items {
		if item.ref.RunID != run || item.ref.AttemptID != attempt {
			continue
		}
		item.mu.Lock()
		if item.snapshot.Reaped && item.outputReaders == 0 && (item.outputsReleased || len(item.outputs) == 0) {
			delete(p.items, key)
		}
		item.mu.Unlock()
	}
}
