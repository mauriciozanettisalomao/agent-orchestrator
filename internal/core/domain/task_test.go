package domain

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

var checks = map[string][]string{"go": {"go test ./..."}}

func spec(id string, deps ...string) Spec {
	return Spec{ID: id, Title: "Slice " + id, SpecFile: SpecsDir + id + ".md", DependsOn: deps, Checks: []string{"go"}}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		plan    Plan
		wantErr string
	}{
		{"valid", Plan{Tasks: []Spec{spec("0.1a"), spec("0.1b", "0.1a")}}, ""},
		{"empty", Plan{}, "no tasks"},
		{"forward dependency", Plan{Tasks: []Spec{spec("a", "b"), spec("b")}}, "not listed before it"},
		{"self dependency", Plan{Tasks: []Spec{spec("a", "a")}}, "not listed before it"},
		{"duplicate", Plan{Tasks: []Spec{spec("a"), spec("a")}}, "listed twice"},
		{"bad id", Plan{Tasks: []Spec{spec("a b")}}, "id must match"},
		{"dotdot id", Plan{Tasks: []Spec{spec("a..b")}}, "id must match"},
		{"spec outside specs dir", Plan{Tasks: []Spec{{ID: "a", Title: "A", SpecFile: "../etc/passwd", Checks: []string{"go"}}}}, "must be a file under"},
		{"unknown check", Plan{Tasks: []Spec{{ID: "a", Title: "A", SpecFile: SpecsDir + "a.md", Checks: []string{"helm"}}}}, `check "helm" is not defined`},
		{"no checks", Plan{Tasks: []Spec{{ID: "a", Title: "A", SpecFile: SpecsDir + "a.md"}}}, "names no checks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.plan.Validate(checks)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
			}
			var planErr *apperrors.InvalidPlanError
			if !errors.As(err, &planErr) {
				t.Fatalf("error %T is not an *apperrors.InvalidPlanError", err)
			}
		})
	}
}

// The texts are today's: errors.Join of the problems, or "plan has no tasks".
func TestValidateTexts(t *testing.T) {
	if err := (Plan{}).Validate(checks); err == nil || err.Error() != "plan has no tasks" {
		t.Errorf("empty plan: %v", err)
	}
	plan := Plan{Tasks: []Spec{{ID: "a", SpecFile: SpecsDir + "a.md", Checks: []string{"go", "helm"}}}}
	want := "task \"a\": missing title\ntask \"a\": check \"helm\" is not defined in config.json"
	if err := plan.Validate(checks); err == nil || err.Error() != want {
		t.Errorf("got %q, want %q", err, want)
	}
}

func TestSpecFileMustBeLocal(t *testing.T) {
	for _, p := range []string{"", "/" + SpecsDir + "a.md", "../" + SpecsDir + "a.md", SpecsDir + "../../a.md", ".orchestrator/a.md"} {
		plan := Plan{Tasks: []Spec{{ID: "a", Title: "A", SpecFile: p, Checks: []string{"go"}}}}
		if err := plan.Validate(checks); err == nil || !strings.Contains(err.Error(), "must be a file under") {
			t.Errorf("%q accepted: %v", p, err)
		}
	}
	for _, p := range []string{SpecsDir + "a.md", "./" + SpecsDir + "a.md", SpecsDir + "x/../a.md"} {
		plan := Plan{Tasks: []Spec{{ID: "a", Title: "A", SpecFile: p, Checks: []string{"go"}}}}
		if err := plan.Validate(checks); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
}

func TestNext(t *testing.T) {
	plan := Plan{Tasks: []Spec{spec("a"), spec("b", "a"), spec("c"), spec("d", "b", "c")}}
	states := map[string]*State{}

	next := func() string {
		s, ok := plan.Next(states)
		if !ok {
			return ""
		}
		return s.ID
	}
	if got := next(); got != "a" {
		t.Fatalf("first: got %q, want a", got)
	}
	states["a"] = &State{ID: "a", Status: StatusPROpen}
	if got := next(); got != "c" { // b waits for a to merge
		t.Fatalf("a open: got %q, want c", got)
	}
	states["c"] = &State{ID: "c", Status: StatusMerged}
	if got := next(); got != "" {
		t.Fatalf("a open, c merged: got %q, want nothing", got)
	}
	states["a"].Status = StatusMerged
	if got := next(); got != "b" {
		t.Fatalf("a merged: got %q, want b", got)
	}
	if w := plan.WaitingOn(plan.Tasks[3], states); len(w) != 1 || w[0] != "b" {
		t.Fatalf("d waiting on %v, want [b]", w)
	}
}

func TestTransitions(t *testing.T) {
	now := time.Now()
	st := &State{ID: "a", Status: StatusPending}
	if err := st.MoveTo(StatusPROpen, now); err == nil {
		t.Fatal("pending -> pr_open must be refused")
	}
	if err := st.MoveTo(StatusImplementing, now); err != nil {
		t.Fatal(err)
	}
	if err := st.Fail("boom", now); err != nil {
		t.Fatal(err)
	}
	if err := st.Retry(now); err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusPending || st.LastError != "" {
		t.Fatalf("after retry without PR: %+v", st)
	}

	st = &State{ID: "b", Status: StatusRevising, PRNumber: 7, PendingReviewIDs: []int64{1}}
	if err := st.Fail("boom", now); err != nil {
		t.Fatal(err)
	}
	if err := st.Retry(now); err != nil {
		t.Fatal(err)
	}
	if st.Status != StatusPROpen || st.PendingReviewIDs != nil {
		t.Fatalf("after retry with PR: %+v", st)
	}
	if err := st.Retry(now); err == nil {
		t.Fatal("retry of a pr_open task must be refused")
	}
}

func TestTransitionErrors(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name string
		do   func(*State) error
		from Status
		want string
		op   string
	}{
		{"move", func(s *State) error { return s.MoveTo(StatusPROpen, now) }, StatusPending, "task 1.2: cannot move from pending to pr_open", apperrors.OpMove},
		{"fail", func(s *State) error { return s.Fail("x", now) }, StatusMerged, "task 1.2: cannot move from merged to needs_human", apperrors.OpMove},
		{"retry", func(s *State) error { return s.Retry(now) }, StatusPROpen, "task 1.2 is pr_open; only needs_human tasks can be retried", apperrors.OpRetry},
		{"reset", func(s *State) error { return s.Reset(now) }, StatusMerged, "task 1.2 is merged; only needs_human or pr_open tasks can be reset", apperrors.OpReset},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &State{ID: "1.2", Status: tt.from}
			err := tt.do(s)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
			var te *apperrors.InvalidTransitionError
			if !errors.As(err, &te) || te.ID != "1.2" || te.From != string(tt.from) || te.Op != tt.op {
				t.Fatalf("typed error = %+v", te)
			}
			if s.Status != tt.from {
				t.Fatalf("status changed to %s on a refused transition", s.Status)
			}
		})
	}
}

func TestBranchName(t *testing.T) {
	got := BranchName(Spec{ID: "0.1a", Title: "Skeleton + CI (Cobra, slog & OTel)"})
	if got != "slice/0.1a-skeleton-ci-cobra-slog-otel" {
		t.Fatalf("got %q", got)
	}
	long := BranchName(Spec{ID: "x", Title: strings.Repeat("abc ", 30)})
	if len(long) > len("slice/x-")+40 || strings.HasSuffix(long, "-") {
		t.Fatalf("long title gave %q", long)
	}
	if got := BranchName(Spec{ID: "Y", Title: "!!!"}); got != "slice/y" {
		t.Fatalf("got %q", got)
	}
}

func TestReset(t *testing.T) {
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	for _, status := range []Status{StatusNeedsHuman, StatusPROpen} {
		s := State{ID: "1.2", Status: status, Branch: "slice/1.2-x", PRNumber: 10, PRURL: "u",
			Attempts: 2, SessionID: "s", AgentReply: "r", CostUSD: 3.5, LastError: "closed",
			HandledReviewIDs: []int64{1}, PendingReviewIDs: []int64{2}}
		if err := s.Reset(now); err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		want := State{ID: "1.2", Status: StatusPending, CostUSD: 3.5, UpdatedAt: now}
		if !reflect.DeepEqual(s, want) {
			t.Errorf("%s: got %+v, want %+v", status, s, want)
		}
	}
	for _, status := range []Status{StatusPending, StatusImplementing, StatusRevising, StatusMerged} {
		s := State{ID: "1.2", Status: status}
		if err := s.Reset(now); err == nil {
			t.Errorf("%s: reset allowed", status)
		}
	}
}
