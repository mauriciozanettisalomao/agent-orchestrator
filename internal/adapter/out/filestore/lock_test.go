package filestore

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

func TestLockIsExclusive(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".orchestrator"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".orchestrator", "run.lock")
	lock := NewRunLock(root)
	unlock, err := lock.Lock("run", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewRunLock(root).Lock("retry", []string{"0.1"})
	var held *apperrors.LockHeldError
	if !errors.As(err, &held) || held.Path != path {
		t.Fatalf("second lock: err = %v, want *apperrors.LockHeldError", err)
	}
	if want := "another orchestrator run holds " + path; err.Error() != want {
		t.Fatalf("text = %q, want %q", err.Error(), want)
	}
	unlock()
	unlock2, err := lock.Lock("run", nil)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock2()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("run.lock has %d bytes, want an empty file", info.Size())
	}
}
