package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
)

func sampleFilter() artifact.UploadFilter {
	python := os.Getenv("PROVING_GROUND_FLOW_PYTHON")
	if !filepath.IsAbs(python) {
		return nil
	}
	return func(ctx context.Context, source *os.File) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, python, "-I", "-c", mitmdump.Importer())
		cmd.Env = []string{"LANG=C.UTF-8"}
		cmd.Stdin = source
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 2 {
				return nil, artifact.ErrInvalidSample
			}
			return nil, errors.New("flow conversion unavailable")
		}
		return out.Bytes(), nil
	}
}
