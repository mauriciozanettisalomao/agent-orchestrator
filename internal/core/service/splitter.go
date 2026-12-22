package service

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
)

var _ in.Splitter = (*Splitter)(nil)

// splitTools lets the planner read the repository and write only under .orchestrator/.
var splitTools = []string{"Read", "Glob", "Grep", "Edit(./.orchestrator/**)", "Write(./.orchestrator/**)"}

// orchestratorDir is the directory of the orchestrator's files, relative to
// the repository root, as git reports paths.
const orchestratorDir = ".orchestrator"

// Splitter asks the agent to draft plan.json and the specs from the design
// document. A human reviews and commits them before any run.
//
// Example: config sdd docs/design.md, no plan.json yet, split -force not given.
//
//	lock "split" []               → refused with *apperrors.LockHeldError if another command holds it
//	load config                   → sdd empty: "split drafts the plan from a design document: …"
//	read docs/design.md           → missing: "design document: <why>"
//	plan.json exists, no -force   → "<plan path> exists: edit it, or pass -force to draft a new one"
//	create .orchestrator/specs/   → the planner writes the specs there
//	coder, split prompt + notes   → allowed tools splitTools (read anything, write .orchestrator/ only);
//	                                transcript in logs/<ts>-split.jsonl
//	git status of the root        → warns about any change outside .orchestrator/ and .gitignore
//	read and validate the plan    → 3 valid slices, every spec file there:
//	                                SplitResult{Reply, Slices: 3, CostUSD, BaseBranch}
//	                                otherwise "the drafted plan needs fixing by hand (or rerun with -force):"
//	                                and every problem, one per line
//
// Ports: Locker, ConfigStorer, DocumentReader, PlanReader, LogStorer, Coder,
// RepoManager, Logger; WithRoot is the directory the planner runs in.
type Splitter struct {
	ports
}

// Split refuses to replace an existing plan unless force is set.
func (s *Splitter) Split(ctx context.Context, force bool) (in.SplitResult, error) {
	var args []string
	if force {
		args = []string{"-force"}
	}
	unlock, err := s.locker.Lock("split", args)
	if err != nil {
		return in.SplitResult{}, err
	}
	defer unlock()

	cfg, err := s.configs.Load()
	if err != nil {
		return in.SplitResult{}, err
	}
	if cfg.SDD == "" {
		return in.SplitResult{}, errors.New("split drafts the plan from a design document: set sdd in config.json, or write plan.json and the specs by hand")
	}
	if _, err := s.docs.SDD(); err != nil {
		return in.SplitResult{}, fmt.Errorf("design document: %w", err)
	}
	if s.plans.Exists() && !force {
		return in.SplitResult{}, fmt.Errorf("%s exists: edit it, or pass -force to draft a new one", s.plans.Path())
	}
	if err := s.plans.CreateSpecsDir(); err != nil {
		return in.SplitResult{}, err
	}
	notes, err := s.docs.SplitNotes()
	if err != nil {
		return in.SplitResult{}, err
	}

	req := domain.CodeRequest{
		Dir:          s.root,
		Prompt:       splitPrompt(cfg, notes.Content),
		AllowedTools: splitTools,
		OnToolUse:    func(tool, detail string) { s.log.Info("tool", "name", tool, "detail", detail) },
	}
	name := time.Now().UTC().Format("20060102T150405Z") + "-split.jsonl"
	if f, err := s.logs.Create(name); err == nil {
		defer f.Close()
		req.Transcript = f
		s.log.Info("agent transcript", "file", path.Join(s.logs.Dir(), name))
	}
	s.log.Info("drafting the plan; this can take several minutes", "sdd", cfg.SDD)
	res, err := s.agent.Code(ctx, req)
	if err != nil {
		return in.SplitResult{}, err
	}
	if len(res.DeniedTools) > 0 {
		s.log.Warn("the planner was denied tools outside its allowlist", "tools", res.DeniedTools)
	}

	// Defense in depth: the permission rules should already confine writes.
	if paths, err := s.git.ChangedPaths(ctx, s.root); err == nil {
		for _, p := range paths {
			if !strings.HasPrefix(p, orchestratorDir+"/") && p != ".gitignore" {
				s.log.Warn("the planner changed a file outside .orchestrator/; review it", "path", p)
			}
		}
	}

	plan, err := s.plans.Read()
	if err != nil {
		return in.SplitResult{}, err
	}
	var errs []error
	if err := plan.Validate(cfg.Checks); err != nil {
		errs = append(errs, err)
	}
	for _, t := range plan.Tasks {
		if err := s.docs.StatSpec(t.SpecFile); err != nil {
			errs = append(errs, fmt.Errorf("task %q: spec file missing: %w", t.ID, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return in.SplitResult{}, fmt.Errorf("the drafted plan needs fixing by hand (or rerun with -force):\n%w", err)
	}
	return in.SplitResult{Reply: res.Text, Slices: len(plan.Tasks), CostUSD: res.CostUSD, BaseBranch: cfg.BaseBranch}, nil
}

// NewSplitter needs WithRoot, WithLocker, WithConfigStorer, WithDocumentReader,
// WithPlanReader, WithLogStorer, WithCoder, WithRepoManager and WithLogger.
func NewSplitter(opts ...Option) *Splitter {
	return &Splitter{ports: newPorts(opts)}
}
