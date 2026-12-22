package service

import (
	"context"
	"fmt"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
)

var _ in.Retrier = (*Retrier)(nil)

// Retrier resumes a slice stopped in needs_human, from where it stopped.
//
// Example: retry 1.2
//
//	lock "retry" [1.2]            → refused with *apperrors.LockHeldError if another command holds it
//	load state
//	1.2 has no state              → `task "1.2" has no state yet`
//	1.2 needs_human, PR #7        → pr_open: the next run looks at #7's reviews again
//	1.2 needs_human, no PR        → pending: the next run implements it again over the files left behind
//	1.2 pending (or any other)    → *apperrors.InvalidTransitionError "task 1.2 is pending; only
//	                                needs_human tasks can be retried", nothing saved
//	save state                    → last error, attempts, session and reply cleared; cost kept
//
// Ports: Locker, StateStorer.
type Retrier struct {
	ports
}

// Retry fails with an *apperrors.InvalidTransitionError on any status but
// needs_human.
func (s *Retrier) Retry(_ context.Context, id string) error {
	unlock, err := s.locker.Lock("retry", []string{id})
	if err != nil {
		return err
	}
	defer unlock()
	states, err := s.stateStore.Load()
	if err != nil {
		return err
	}
	st, ok := states[id]
	if !ok {
		return fmt.Errorf("task %q has no state yet", id)
	}
	if err := st.Retry(time.Now()); err != nil {
		return err
	}
	return s.stateStore.Save(states)
}

// NewRetrier needs WithLocker and WithStateStorer.
func NewRetrier(opts ...Option) *Retrier {
	return &Retrier{ports: newPorts(opts)}
}
