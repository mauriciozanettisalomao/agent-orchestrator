package filestore

import (
	"os"
	"syscall"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

var _ out.Locker = (*RunLock)(nil)

// RunLock is the flock on .orchestrator/run.lock that serializes the commands
// changing state. The file stays empty: only the flock matters.
type RunLock struct {
	ws workspace
}

// Lock takes an exclusive, non-blocking lock so two runs (say, an overlapping
// cron) never work on the same state. The OS releases it if the process dies.
// When another run holds it, the error is an *apperrors.LockHeldError.
// command and args are not recorded yet (slice 1.1 writes the holder).
func (l *RunLock) Lock(command string, args []string) (unlock func(), err error) {
	path := l.ws.lockPath()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, &apperrors.LockHeldError{Path: path}
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// NewRunLock returns the run lock of the repository at root.
func NewRunLock(root string) *RunLock {
	return &RunLock{ws: workspace{root: root}}
}
