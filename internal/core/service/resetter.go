package service

import (
	"context"
	"fmt"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
)

var _ in.Resetter = (*Resetter)(nil)

// Resetter sends a slice back to pending with nothing left of its earlier
// work: its worktree and local branch are removed and its pull request
// forgotten. It does not touch GitHub: close an open pull request there first.
//
// Example: reset 1.2, after rewriting its spec
//
//	lock "reset" [1.2]            → refused with *apperrors.LockHeldError if another command holds it
//	load state
//	1.2 has no state              → `task "1.2" has no state yet`
//	1.2 pr_open, PR #7, $3.10     → pending, no branch, no PR, no attempts, cost still $3.10
//	1.2 merged (or implementing…) → *apperrors.InvalidTransitionError "task 1.2 is merged; only
//	                                needs_human or pr_open tasks can be reset", nothing removed
//	remove worktrees/1.2          → an error: "remove worktree: …", nothing saved
//	delete branch slice/1.2-…     → an error: "delete branch slice/1.2-…: …", nothing saved
//	save state                    → the next run implements 1.2 from the base branch
//
// Ports: Locker, StateStorer, Worktreer, RepoManager.
type Resetter struct {
	ports
}

// Reset fails with an *apperrors.InvalidTransitionError unless the slice is
// needs_human or pr_open.
func (s *Resetter) Reset(ctx context.Context, id string) error {
	unlock, err := s.locker.Lock("reset", []string{id})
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
	branch := st.Branch
	if err := st.Reset(time.Now()); err != nil {
		return err
	}
	if err := s.git.RemoveWorktree(ctx, s.worktrees.Path(id)); err != nil {
		return fmt.Errorf("remove worktree: %w", err)
	}
	if branch != "" {
		if err := s.git.DeleteBranch(ctx, branch); err != nil {
			return fmt.Errorf("delete branch %s: %w", branch, err)
		}
	}
	return s.stateStore.Save(states)
}

// NewResetter needs WithLocker, WithStateStorer, WithWorktreer and
// WithRepoManager.
func NewResetter(opts ...Option) *Resetter {
	return &Resetter{ports: newPorts(opts)}
}
