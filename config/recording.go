package config

import (
	"encoding/json"
	"errors"
	"io"
	"os"
)

// RecordingExecutionSettings configures deployment-owned Linux execution resources.
type RecordingExecutionSettings struct {
	Executable   string `json:"executable"`
	Workspace    string `json:"workspace"`
	CgroupRoot   string `json:"cgroup_root"`
	ArtifactRoot string `json:"artifact_root"`
	Listen       string `json:"listen"`
}

// ReadRecordingExecution reads an explicitly configured local recording lane.
func ReadRecordingExecution(path string) (RecordingExecutionSettings, error) {
	file, err := os.Open(path)
	if err != nil {
		return RecordingExecutionSettings{}, err
	}
	defer file.Close()
	var value RecordingExecutionSettings
	const maximum = 64 * 1024
	limited := &io.LimitedReader{R: file, N: maximum + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return RecordingExecutionSettings{}, errors.New("invalid recording execution settings")
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) || limited.N == 0 {
		return RecordingExecutionSettings{}, errors.New("recording execution settings require one JSON object")
	}
	return value, nil
}
