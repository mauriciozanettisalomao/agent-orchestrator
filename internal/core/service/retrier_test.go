package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

func stoppedState(prNumber int) *domain.State {
	return &domain.State{
		ID: "1.2", Status: domain.StatusNeedsHuman, Branch: "slice/1.2-slice-1-2",
		PRNumber: prNumber, Attempts: 3, SessionID: "s-1", AgentReply: "done",
		CostUSD: 3.1, HandledReviewIDs: []int64{1}, PendingReviewIDs: []int64{2},
		LastError: "no green result after 3 attempts", UpdatedAt: time.Now().Add(-time.Hour),
	}
}

func TestRetrierResumes(t *testing.T) {
	tests := []struct {
		name     string
		prNumber int
		want     domain.Status
	}{
		{"with a pull request, back to review", 7, domain.StatusPROpen},
		{"without one, implemented again", 0, domain.StatusPending},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			locker := &fakeLocker{}
			states := &fakeStates{states: map[string]*domain.State{"1.2": stoppedState(tt.prNumber)}}
			if err := NewRetrier(WithLocker(locker), WithStateStorer(states)).Retry(context.Background(), "1.2"); err != nil {
				t.Fatal(err)
			}
			if len(locker.calls) != 1 || locker.calls[0].command != "retry" || !slices.Equal(locker.calls[0].args, []string{"1.2"}) || locker.unlocked != 1 {
				t.Fatalf("lock calls = %+v, unlocked %d", locker.calls, locker.unlocked)
			}
			if len(states.saved) != 1 {
				t.Fatalf("saved %d times, want 1", len(states.saved))
			}
			st := states.last()["1.2"]
			if st.Status != tt.want || st.PRNumber != tt.prNumber {
				t.Fatalf("status = %s, PR %d, want %s", st.Status, st.PRNumber, tt.want)
			}
			if st.LastError != "" || st.Attempts != 0 || st.SessionID != "" || st.AgentReply != "" || st.PendingReviewIDs != nil {
				t.Fatalf("not cleared: %+v", st)
			}
			if st.CostUSD != 3.1 || !slices.Equal(st.HandledReviewIDs, []int64{1}) {
				t.Fatalf("lost cost or handled reviews: %+v", st)
			}
		})
	}
}

func TestRetrierRefuses(t *testing.T) {
	t.Run("unknown id", func(t *testing.T) {
		states := &fakeStates{states: map[string]*domain.State{}}
		err := NewRetrier(WithLocker(&fakeLocker{}), WithStateStorer(states)).Retry(context.Background(), "9.9")
		if want := `task "9.9" has no state yet`; err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if len(states.saved) != 0 {
			t.Fatal("saved state")
		}
	})

	t.Run("a pending slice", func(t *testing.T) {
		states := &fakeStates{states: map[string]*domain.State{"1.2": {ID: "1.2", Status: domain.StatusPending}}}
		err := NewRetrier(WithLocker(&fakeLocker{}), WithStateStorer(states)).Retry(context.Background(), "1.2")
		var invalid *apperrors.InvalidTransitionError
		if !errors.As(err, &invalid) {
			t.Fatalf("err = %v, want *apperrors.InvalidTransitionError", err)
		}
		if want := "task 1.2 is pending; only needs_human tasks can be retried"; err.Error() != want {
			t.Fatalf("err = %q, want %q", err, want)
		}
		if len(states.saved) != 0 {
			t.Fatal("saved state")
		}
	})

	t.Run("lock held", func(t *testing.T) {
		states := &fakeStates{states: map[string]*domain.State{"1.2": stoppedState(7)}}
		err := NewRetrier(WithLocker(&fakeLocker{held: true}), WithStateStorer(states)).Retry(context.Background(), "1.2")
		var held *apperrors.LockHeldError
		if !errors.As(err, &held) {
			t.Fatalf("err = %v, want *apperrors.LockHeldError", err)
		}
		if len(states.saved) != 0 {
			t.Fatal("saved state without the lock")
		}
	})
}
