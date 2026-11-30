package experiment

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func runIDValid(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func readRun(dir, id string) (Run, error) {
	if !runIDValid(id) {
		return Run{}, ErrNotFound
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("read experiment record: %w", err)
	}
	var run Run
	if err := json.Unmarshal(data, &run); err != nil {
		return Run{}, fmt.Errorf("decode experiment record: %w", err)
	}
	if run.ID != id || !run.Parameters.valid() {
		return Run{}, fmt.Errorf("experiment record has invalid identity or parameters")
	}
	return run, nil
}

func saveRun(dir string, run Run) error {
	data, err := json.MarshalIndent(run, "", "  ")
	if err != nil {
		return fmt.Errorf("encode experiment record: %w", err)
	}
	file, err := os.CreateTemp(dir, ".run-*")
	if err != nil {
		return fmt.Errorf("create experiment record: %w", err)
	}
	defer os.Remove(file.Name()) // Rename consumes the temporary file on success.
	_, writeErr := file.Write(append(data, '\n'))
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("write experiment record: %w", err)
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, run.ID+".json")); err != nil {
		return fmt.Errorf("publish experiment record: %w", err)
	}
	return nil
}
