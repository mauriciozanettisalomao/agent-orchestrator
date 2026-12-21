package apperrors

import (
	"errors"
	"fmt"
	"testing"
)

func TestErrorTexts(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{&UsageLimitError{Message: "You've hit your limit · resets 11:50pm"}, "claude usage limit reached: You've hit your limit · resets 11:50pm"},
		{&LockHeldError{Path: "/repo/.orchestrator/run.lock"}, "another orchestrator run holds /repo/.orchestrator/run.lock"},
		{&InvalidTransitionError{ID: "1.2", From: "pending", To: "pr_open", Op: OpMove}, "task 1.2: cannot move from pending to pr_open"},
		{&InvalidTransitionError{ID: "1.2", From: "pr_open", To: "pending", Op: OpRetry}, "task 1.2 is pr_open; only needs_human tasks can be retried"},
		{&InvalidTransitionError{ID: "1.2", From: "merged", To: "pending", Op: OpReset}, "task 1.2 is merged; only needs_human or pr_open tasks can be reset"},
		{&NotFoundError{Kind: "task", ID: "9"}, `task "9" not found`},
		{&InvalidPlanError{Problems: []error{errors.New("a"), errors.New("b")}}, "a\nb"},
		{&InvalidPlanError{}, "invalid plan"},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.want {
			t.Errorf("%T: got %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestInvalidPlanErrorUnwraps(t *testing.T) {
	sentinel := errors.New("task \"a\": missing title")
	err := fmt.Errorf("plan.json is invalid:\n%w", &InvalidPlanError{Problems: []error{sentinel}})
	if !errors.Is(err, sentinel) {
		t.Fatal("errors.Is does not reach a problem")
	}
	var planErr *InvalidPlanError
	if !errors.As(err, &planErr) || len(planErr.Problems) != 1 {
		t.Fatalf("errors.As: %v", err)
	}
}
