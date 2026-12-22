package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

type splitFixture struct {
	locker  *fakeLocker
	configs *fakeConfigs
	docs    *fakeDocs
	plans   *fakePlans
	logs    *fakeLogs
	coder   *fakeCoder
	repo    *fakeRepo
}

func splitConfig(t *testing.T) domain.Config {
	t.Helper()
	cfg, err := domain.PresetConfig("go")
	if err != nil {
		t.Fatal(err)
	}
	cfg.GitHubRepo = "acme/my-service"
	cfg.SDD = "docs/design.md"
	cfg.Reviewers = []string{"alice"}
	return cfg
}

func threeSlices() domain.Plan {
	var plan domain.Plan
	for i, id := range []string{"1.1", "1.2", "1.3"} {
		spec := domain.Spec{ID: id, Title: "Slice " + id, SpecFile: domain.SpecsDir + id + ".md", Checks: []string{"go"}}
		if i > 0 {
			spec.DependsOn = []string{plan.Tasks[i-1].ID}
		}
		plan.Tasks = append(plan.Tasks, spec)
	}
	return plan
}

// newSplitFixture is a repository with a design document and a planner that
// drafts the three-slice plan and its specs.
func newSplitFixture(t *testing.T) *splitFixture {
	f := &splitFixture{
		locker:  &fakeLocker{},
		configs: &fakeConfigs{cfg: splitConfig(t), exists: true},
		docs: &fakeDocs{
			sdd:   domain.Document{Path: "docs/design.md", Content: "# Design"},
			notes: domain.Document{Content: "keep slices small"},
			specs: map[string]string{},
		},
		plans: &fakePlans{},
		logs:  &fakeLogs{},
		repo:  &fakeRepo{changedPaths: []string{".orchestrator/plan.json", ".orchestrator/specs/1.1.md"}},
	}
	f.coder = &fakeCoder{
		script: []coderTurn{{res: domain.CodeResult{Text: "- 1.1\n- 1.2\n- 1.3", CostUSD: 1.25}}},
		onCode: func(domain.CodeRequest) { // the planner writes the plan and the specs
			f.plans.plan, f.plans.exists = threeSlices(), true
			for _, spec := range threeSlices().Tasks {
				f.docs.specs[spec.SpecFile] = "# " + spec.ID
			}
		},
	}
	return f
}

func (f *splitFixture) splitter() *Splitter {
	return NewSplitter(
		WithRoot("/repo"),
		WithLocker(f.locker),
		WithConfigStorer(f.configs),
		WithDocumentReader(f.docs),
		WithPlanReader(f.plans),
		WithLogStorer(f.logs),
		WithCoder(f.coder),
		WithRepoManager(f.repo),
		WithLogger(discardLogger()),
	)
}

func TestSplitterDraftsThePlan(t *testing.T) {
	f := newSplitFixture(t)
	res, err := f.splitter().Split(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reply != "- 1.1\n- 1.2\n- 1.3" || res.Slices != 3 || res.CostUSD != 1.25 || res.BaseBranch != "main" {
		t.Fatalf("result = %+v", res)
	}
	if len(f.locker.calls) != 1 || f.locker.calls[0].command != "split" || f.locker.calls[0].args != nil || f.locker.unlocked != 1 {
		t.Fatalf("lock calls = %+v, unlocked %d", f.locker.calls, f.locker.unlocked)
	}
	if !f.plans.specsDirCalled {
		t.Fatal("the specs directory was not created")
	}
	if len(f.coder.requests) != 1 {
		t.Fatalf("coder called %d times, want 1", len(f.coder.requests))
	}
	req := f.coder.requests[0]
	if req.Dir != "/repo" || req.Prompt != splitPrompt(f.configs.cfg, "keep slices small") || !slices.Equal(req.AllowedTools, splitTools) {
		t.Fatalf("request: dir %q, tools %q, prompt:\n%s", req.Dir, req.AllowedTools, req.Prompt)
	}
	if req.Transcript == nil {
		t.Fatal("no transcript")
	}
	if names := f.logs.names(); len(names) != 1 || !strings.HasSuffix(names[0], "-split.jsonl") {
		t.Fatalf("logs = %v", names)
	}
	if !slices.Equal(f.repo.calls, []string{"ChangedPaths /repo"}) {
		t.Fatalf("git calls = %v", f.repo.calls)
	}
}

func TestSplitterForceReplacesAPlan(t *testing.T) {
	f := newSplitFixture(t)
	f.plans.exists = true
	res, err := f.splitter().Split(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Slices != 3 {
		t.Fatalf("result = %+v", res)
	}
	if !slices.Equal(f.locker.calls[0].args, []string{"-force"}) {
		t.Fatalf("lock args = %q", f.locker.calls[0].args)
	}
	if len(f.coder.requests) != 1 {
		t.Fatalf("coder called %d times, want 1", len(f.coder.requests))
	}
	req := f.coder.requests[0]
	if req.Prompt != splitPrompt(f.configs.cfg, "keep slices small") || !slices.Equal(req.AllowedTools, splitTools) {
		t.Fatalf("request: tools %q, prompt:\n%s", req.AllowedTools, req.Prompt)
	}
}

// splitTools is the planner's allowlist exactly as before the move.
func TestSplitTools(t *testing.T) {
	want := []string{"Read", "Glob", "Grep", "Edit(./.orchestrator/**)", "Write(./.orchestrator/**)"}
	if !slices.Equal(splitTools, want) {
		t.Fatalf("splitTools = %q, want %q", splitTools, want)
	}
}

func TestSplitterRefuses(t *testing.T) {
	tests := []struct {
		name    string
		arrange func(f *splitFixture)
		force   bool
		want    string
	}{
		{
			name:    "no sdd in the config",
			arrange: func(f *splitFixture) { f.configs.cfg.SDD = "" },
			want:    "split drafts the plan from a design document: set sdd in config.json, or write plan.json and the specs by hand",
		},
		{
			name: "the design document is missing",
			arrange: func(f *splitFixture) {
				f.docs.sddErr = errors.New("stat /repo/docs/design.md: no such file or directory")
			},
			want: "design document: stat /repo/docs/design.md: no such file or directory",
		},
		{
			name:    "a plan exists and no force",
			arrange: func(f *splitFixture) { f.plans.exists = true },
			want:    "/repo/.orchestrator/plan.json exists: edit it, or pass -force to draft a new one",
		},
		{
			name:    "the config does not load",
			arrange: func(f *splitFixture) { f.configs.loadErr = errors.New("config.json: unknown field") },
			want:    "config.json: unknown field",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSplitFixture(t)
			tt.arrange(f)
			_, err := f.splitter().Split(context.Background(), tt.force)
			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			if len(f.coder.requests) != 0 || f.plans.specsDirCalled {
				t.Fatalf("the planner ran (%d calls) or the specs dir was created (%v)", len(f.coder.requests), f.plans.specsDirCalled)
			}
			if f.locker.unlocked != 1 {
				t.Fatalf("unlocked %d times, want 1", f.locker.unlocked)
			}
		})
	}
}

func TestSplitterLockHeld(t *testing.T) {
	f := newSplitFixture(t)
	f.locker.held = true
	_, err := f.splitter().Split(context.Background(), false)
	var held *apperrors.LockHeldError
	if !errors.As(err, &held) {
		t.Fatalf("err = %v, want *apperrors.LockHeldError", err)
	}
	if len(f.coder.requests) != 0 {
		t.Fatal("the planner ran without the lock")
	}
}

func TestSplitterDraftNeedsFixing(t *testing.T) {
	const prefix = "the drafted plan needs fixing by hand (or rerun with -force):\n"
	tests := []struct {
		name   string
		draft  func(f *splitFixture)
		wantIn []string
	}{
		{
			name: "fails validation",
			draft: func(f *splitFixture) {
				f.plans.plan.Tasks[1].Checks = []string{"helm"}
			},
			wantIn: []string{`check "helm" is not defined`},
		},
		{
			name: "names a missing spec file",
			draft: func(f *splitFixture) {
				delete(f.docs.specs, domain.SpecsDir+"1.3.md")
			},
			wantIn: []string{`task "1.3": spec file missing: stat .orchestrator/specs/1.3.md: no such file or directory`},
		},
		{
			name: "both, every problem listed",
			draft: func(f *splitFixture) {
				f.plans.plan.Tasks[1].Checks = []string{"helm"}
				delete(f.docs.specs, domain.SpecsDir+"1.3.md")
			},
			wantIn: []string{`check "helm" is not defined`, `task "1.3": spec file missing`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSplitFixture(t)
			write := f.coder.onCode
			f.coder.onCode = func(req domain.CodeRequest) {
				write(req)
				tt.draft(f)
			}
			_, err := f.splitter().Split(context.Background(), false)
			if err == nil || !strings.HasPrefix(err.Error(), prefix) {
				t.Fatalf("err = %v, want the prefix %q", err, prefix)
			}
			for _, want := range tt.wantIn {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to contain %q", err, want)
				}
			}
		})
	}
}

func TestSplitterCoderError(t *testing.T) {
	f := newSplitFixture(t)
	limit := &apperrors.UsageLimitError{Message: "resets 11pm"}
	f.coder.script[0].err = limit
	_, err := f.splitter().Split(context.Background(), false)
	if !errors.Is(err, limit) {
		t.Fatalf("err = %v, want the coder's error", err)
	}
}
