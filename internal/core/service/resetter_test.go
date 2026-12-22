package service

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

func newResetter(locker *fakeLocker, states *fakeStates, repo *fakeRepo) *Resetter {
	return NewResetter(WithLocker(locker), WithStateStorer(states), WithWorktreer(fakeWorktrees{}), WithRepoManager(repo))
}

func TestResetterStartsOver(t *testing.T) {
	for _, status := range []domain.Status{domain.StatusNeedsHuman, domain.StatusPROpen} {
		t.Run(string(status), func(t *testing.T) {
			before := stoppedState(7)
			before.Status = status
			locker := &fakeLocker{}
			states := &fakeStates{states: map[string]*domain.State{"1.2": before}}
			repo := &fakeRepo{}
			if err := newResetter(locker, states, repo).Reset(context.Background(), "1.2"); err != nil {
				t.Fatal(err)
			}
			if len(locker.calls) != 1 || locker.calls[0].command != "reset" || !slices.Equal(locker.calls[0].args, []string{"1.2"}) || locker.unlocked != 1 {
				t.Fatalf("lock calls = %+v, unlocked %d", locker.calls, locker.unlocked)
			}
			wantCalls := []string{"RemoveWorktree /repo/.orchestrator/worktrees/1.2", "DeleteBranch slice/1.2-slice-1-2"}
			if !slices.Equal(repo.calls, wantCalls) {
				t.Fatalf("git calls = %q, want %q", repo.calls, wantCalls)
			}
			if len(states.saved) != 1 {
				t.Fatalf("saved %d times, want 1", len(states.saved))
			}
			st := states.last()["1.2"]
			// Nothing of the earlier work is left but the cost.
			want := domain.State{ID: "1.2", Status: domain.StatusPending, CostUSD: 3.1, UpdatedAt: st.UpdatedAt}
			if !reflect.DeepEqual(*st, want) || !st.UpdatedAt.After(before.UpdatedAt) {
				t.Fatalf("state = %+v, want %+v", *st, want)
			}
		})
	}
}

func TestResetterWithoutBranchDeletesNoBranch(t *testing.T) {
	before := stoppedState(0)
	before.Branch = ""
	repo := &fakeRepo{}
	states := &fakeStates{states: map[string]*domain.State{"1.2": before}}
	if err := newResetter(&fakeLocker{}, states, repo).Reset(context.Background(), "1.2"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(repo.calls, []string{"RemoveWorktree /repo/.orchestrator/worktrees/1.2"}) {
		t.Fatalf("git calls = %q", repo.calls)
	}
}

func TestResetterRefuses(t *testing.T) {
	for _, status := range []domain.Status{domain.StatusPending, domain.StatusImplementing, domain.StatusRevising, domain.StatusMerged} {
		t.Run(string(status), func(t *testing.T) {
			before := stoppedState(7)
			before.Status = status
			states := &fakeStates{states: map[string]*domain.State{"1.2": before}}
			repo := &fakeRepo{}
			err := newResetter(&fakeLocker{}, states, repo).Reset(context.Background(), "1.2")
			var invalid *apperrors.InvalidTransitionError
			if !errors.As(err, &invalid) {
				t.Fatalf("err = %v, want *apperrors.InvalidTransitionError", err)
			}
			if want := "task 1.2 is " + string(status) + "; only needs_human or pr_open tasks can be reset"; err.Error() != want {
				t.Fatalf("err = %q, want %q", err, want)
			}
			if len(repo.calls) != 0 || len(states.saved) != 0 {
				t.Fatalf("git calls %q, saved %d times", repo.calls, len(states.saved))
			}
		})
	}

	t.Run("unknown id", func(t *testing.T) {
		states := &fakeStates{states: map[string]*domain.State{}}
		err := newResetter(&fakeLocker{}, states, &fakeRepo{}).Reset(context.Background(), "9.9")
		if want := `task "9.9" has no state yet`; err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})

	t.Run("lock held", func(t *testing.T) {
		states := &fakeStates{states: map[string]*domain.State{"1.2": stoppedState(7)}}
		repo := &fakeRepo{}
		err := newResetter(&fakeLocker{held: true}, states, repo).Reset(context.Background(), "1.2")
		var held *apperrors.LockHeldError
		if !errors.As(err, &held) {
			t.Fatalf("err = %v, want *apperrors.LockHeldError", err)
		}
		if len(repo.calls) != 0 || len(states.saved) != 0 {
			t.Fatal("changed something without the lock")
		}
	})
}

func TestResetterGitErrorsSaveNothing(t *testing.T) {
	tests := []struct {
		method string
		want   string
	}{
		{"RemoveWorktree", "remove worktree: worktree is locked"},
		{"DeleteBranch", "delete branch slice/1.2-slice-1-2: worktree is locked"},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			states := &fakeStates{states: map[string]*domain.State{"1.2": stoppedState(7)}}
			repo := &fakeRepo{errs: map[string]error{tt.method: errors.New("worktree is locked")}}
			err := newResetter(&fakeLocker{}, states, repo).Reset(context.Background(), "1.2")
			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if len(states.saved) != 0 {
				t.Fatal("saved state after a git error")
			}
			if tt.method == "RemoveWorktree" && slices.ContainsFunc(repo.calls, func(c string) bool { return strings.HasPrefix(c, "DeleteBranch") }) {
				t.Fatal("deleted the branch after the worktree could not be removed")
			}
		})
	}
}
