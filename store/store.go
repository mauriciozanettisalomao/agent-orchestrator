// Package store persists task state to a JSON file and serializes runs.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/mauriciozanettisalomao/agent-orchestrator/task"
)

type file struct {
	Version int                    `json:"version"`
	Tasks   map[string]*task.State `json:"tasks"`
}

// Load returns an empty map when the file does not exist yet.
func Load(path string) (map[string]*task.State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]*task.State{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if f.Tasks == nil {
		f.Tasks = map[string]*task.State{}
	}
	return f.Tasks, nil
}

// Save writes atomically (temp file + rename), so a crash never leaves a
// half-written state file behind.
func Save(path string, states map[string]*task.State) error {
	data, err := json.MarshalIndent(file{Version: 1, Tasks: states}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Lock takes an exclusive, non-blocking lock so two runs (say, an overlapping
// cron) never work on the same state. The OS releases it if the process dies.
func Lock(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another orchestrator run holds %s", path)
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
