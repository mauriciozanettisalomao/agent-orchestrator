// Package apperrors holds the typed errors that cross the core's boundary.
// Callers tell them apart with errors.As; their texts are the ones the CLI
// prints, so they do not change.
package apperrors

import (
	"errors"
	"fmt"
	"time"
)

// UsageLimitError means the account's usage limit is reached. Retrying before
// it resets fails the same way, so callers should stop instead of retrying.
type UsageLimitError struct {
	Message string // claude's own text, which says when the limit resets
}

func (e *UsageLimitError) Error() string {
	return "claude usage limit reached: " + e.Message
}

// LockHolder describes the process holding the run lock. It lives here rather
// than in the domain because the domain imports this package; the domain
// re-exports it as domain.LockHolder. It is filled from slice 1.1 on.
type LockHolder struct {
	PID       int
	Command   string
	Args      []string
	StartedAt time.Time
}

// LockHeldError means another orchestrator command holds the run lock.
type LockHeldError struct {
	Path   string     // the lock file
	Holder LockHolder // zero when unknown
}

func (e *LockHeldError) Error() string {
	return "another orchestrator run holds " + e.Path
}

// The operations that can refuse a transition. Each has its own text.
const (
	OpMove  = "move"
	OpRetry = "retry"
	OpReset = "reset"
)

// InvalidTransitionError means a task cannot go from its status to the one
// asked for. Op says which operation refused it (OpMove, OpRetry or OpReset);
// it picks the text, which is the same as before the typed errors.
type InvalidTransitionError struct {
	ID   string
	From string
	To   string
	Op   string
}

func (e *InvalidTransitionError) Error() string {
	switch e.Op {
	case OpRetry:
		return fmt.Sprintf("task %s is %s; only needs_human tasks can be retried", e.ID, e.From)
	case OpReset:
		return fmt.Sprintf("task %s is %s; only needs_human or pr_open tasks can be reset", e.ID, e.From)
	default:
		return fmt.Sprintf("task %s: cannot move from %s to %s", e.ID, e.From, e.To)
	}
}

// NotFoundError means there is no Kind (a task, a log file…) with that ID.
type NotFoundError struct {
	Kind string
	ID   string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("%s %q not found", e.Kind, e.ID)
}

// InvalidPlanError lists every problem of a plan, so a human can fix it in
// one pass. Its text is the problems, one per line.
type InvalidPlanError struct {
	Problems []error
}

func (e *InvalidPlanError) Error() string {
	joined := errors.Join(e.Problems...)
	if joined == nil {
		return "invalid plan"
	}
	return joined.Error()
}

func (e *InvalidPlanError) Unwrap() []error { return e.Problems }
