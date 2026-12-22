//go:build !linux

package main

import (
	"context"
	"errors"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/transport"
)

func assembleRecording(_ context.Context, _ persistence.Runs, _ *runtime.AdmissionGate, settings config.DatabaseSettings, _ *startupRecovery) (transport.RunSubmitter, *liveArtifacts, func(), error) {
	if settings.RecordingExecutionPath != "" && !settings.Isolated() {
		return nil, nil, nil, errors.New("recording execution requires Linux")
	}
	if !settings.Isolated() {
		preview, err := config.ReadPreviewSettings(settings.PreviewBindingsPath)
		if err != nil {
			return nil, nil, nil, err
		}
		if preview != nil && preview.Load != nil && preview.Load.Execution != nil {
			return nil, nil, nil, errors.New("k6 execution requires Linux")
		}
	}
	return nil, nil, nil, nil
}
