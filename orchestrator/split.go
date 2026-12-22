package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/filestore"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/gitcli"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

// splitTools lets the planner read the repository and write only under .orchestrator/.
var splitTools = []string{"Read", "Glob", "Grep", "Edit(./.orchestrator/**)", "Write(./.orchestrator/**)"}

// Split asks the agent to draft plan.json and the specs from the design
// document. A human reviews and commits them before any run.
func Split(ctx context.Context, root string, force bool, w io.Writer, log *slog.Logger) error {
	var args []string
	if force {
		args = []string{"-force"}
	}
	var locker out.Locker = filestore.NewRunLock(root)
	unlock, err := locker.Lock("split", args)
	if err != nil {
		return err
	}
	defer unlock()

	var configs out.ConfigStorer = filestore.NewConfigStore(root)
	cfg, err := configs.Load()
	if err != nil {
		return err
	}
	if cfg.SDD == "" {
		return errors.New("split drafts the plan from a design document: set sdd in config.json, or write plan.json and the specs by hand")
	}
	var (
		docs  out.DocumentReader = filestore.NewDocumentStore(root, cfg.SDD)
		plans out.PlanReader     = filestore.NewPlanStore(root)
		logs  out.LogStorer      = filestore.NewLogStore(root)
		repo  out.RepoManager    = gitcli.New(root)
	)
	return split(ctx, root, force, cfg, docs, plans, logs, repo, newAgent(cfg, splitTools), w, log)
}

func split(ctx context.Context, root string, force bool, cfg domain.Config, docs out.DocumentReader, plans out.PlanReader,
	logs out.LogStorer, repo out.RepoManager, coder out.Coder, w io.Writer, log *slog.Logger) error {
	if _, err := docs.SDD(); err != nil {
		return fmt.Errorf("design document: %w", err)
	}
	if plans.Exists() && !force {
		return fmt.Errorf("%s exists: edit it, or pass -force to draft a new one", plans.Path())
	}
	if err := plans.CreateSpecsDir(); err != nil {
		return err
	}
	notes, err := docs.SplitNotes()
	if err != nil {
		return err
	}

	req := domain.CodeRequest{
		Dir:       root,
		Prompt:    splitPrompt(cfg, notes.Content),
		OnToolUse: func(tool, detail string) { log.Info("tool", "name", tool, "detail", detail) },
	}
	name := time.Now().UTC().Format("20060102T150405Z") + "-split.jsonl"
	if f, err := logs.Create(name); err == nil {
		defer f.Close()
		req.Transcript = f
		log.Info("agent transcript", "file", path.Join(logs.Dir(), name))
	}
	log.Info("drafting the plan; this can take several minutes", "sdd", cfg.SDD)
	res, err := coder.Code(ctx, req)
	if err != nil {
		return err
	}
	if len(res.DeniedTools) > 0 {
		log.Warn("the planner was denied tools outside its allowlist", "tools", res.DeniedTools)
	}

	// Defense in depth: the permission rules should already confine writes.
	if paths, err := repo.ChangedPaths(ctx, root); err == nil {
		for _, p := range paths {
			if !strings.HasPrefix(p, orchestratorDir+"/") && p != ".gitignore" {
				log.Warn("the planner changed a file outside .orchestrator/; review it", "path", p)
			}
		}
	}

	plan, err := plans.Read()
	if err != nil {
		return err
	}
	var errs []error
	if err := plan.Validate(cfg.Checks); err != nil {
		errs = append(errs, err)
	}
	for _, t := range plan.Tasks {
		if err := docs.StatSpec(t.SpecFile); err != nil {
			errs = append(errs, fmt.Errorf("task %q: spec file missing: %w", t.ID, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("the drafted plan needs fixing by hand (or rerun with -force):\n%w", err)
	}

	fmt.Fprintf(w, "%s\n\nDrafted %d slices (cost $%.2f). Review .orchestrator/plan.json and .orchestrator/specs/, then commit and push them to %s before `run`.\n",
		res.Text, len(plan.Tasks), res.CostUSD, cfg.BaseBranch)
	return nil
}
