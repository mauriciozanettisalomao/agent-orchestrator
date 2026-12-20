package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/agent"
	"github.com/mauriciozanettisalomao/agent-orchestrator/git"
	"github.com/mauriciozanettisalomao/agent-orchestrator/store"
	"github.com/mauriciozanettisalomao/agent-orchestrator/task"
)

// splitTools lets the planner read the repository and write only under .orchestrator/.
var splitTools = []string{"Read", "Glob", "Grep", "Edit(./.orchestrator/**)", "Write(./.orchestrator/**)"}

// Split asks the agent to draft plan.json and the specs from the design
// document. A human reviews and commits them before any run.
func Split(ctx context.Context, root string, force bool, out io.Writer, log *slog.Logger) error {
	ws := Workspace{Root: root}
	unlock, err := store.Lock(ws.LockPath())
	if err != nil {
		return err
	}
	defer unlock()

	cfg, err := LoadConfig(ws.ConfigPath())
	if err != nil {
		return err
	}
	if cfg.SDD == "" {
		return errors.New("split drafts the plan from a design document: set sdd in config.json, or write plan.json and the specs by hand")
	}
	if _, err := os.Stat(filepath.Join(root, cfg.SDD)); err != nil {
		return fmt.Errorf("design document: %w", err)
	}
	if _, err := os.Stat(ws.PlanPath()); err == nil && !force {
		return fmt.Errorf("%s exists: edit it, or pass -force to draft a new one", ws.PlanPath())
	}
	if err := os.MkdirAll(ws.SpecsDir(), 0o755); err != nil {
		return err
	}
	notes, err := os.ReadFile(ws.SplitNotesPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	req := agent.Request{
		Dir:       root,
		Prompt:    splitPrompt(cfg, string(notes)),
		OnToolUse: func(tool, detail string) { log.Info("tool", "name", tool, "detail", detail) },
	}
	if err := os.MkdirAll(ws.LogsDir(), 0o700); err == nil {
		path := filepath.Join(ws.LogsDir(), time.Now().UTC().Format("20060102T150405Z")+"-split.jsonl")
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			defer f.Close()
			req.Transcript = f
			log.Info("agent transcript", "file", path)
		}
	}
	log.Info("drafting the plan; this can take several minutes", "sdd", cfg.SDD)
	res, err := newAgent(cfg, splitTools).Run(ctx, req)
	if err != nil {
		return err
	}
	if len(res.DeniedTools) > 0 {
		log.Warn("the planner was denied tools outside its allowlist", "tools", res.DeniedTools)
	}

	// Defense in depth: the permission rules should already confine writes.
	repo := git.Repo{Dir: root}
	if paths, err := repo.ChangedPaths(ctx, root); err == nil {
		for _, p := range paths {
			if !strings.HasPrefix(p, orchestratorDir+"/") && p != ".gitignore" {
				log.Warn("the planner changed a file outside .orchestrator/; review it", "path", p)
			}
		}
	}

	plan, err := task.LoadPlan(ws.PlanPath())
	if err != nil {
		return err
	}
	var errs []error
	if err := plan.Validate(cfg.Checks); err != nil {
		errs = append(errs, err)
	}
	for _, t := range plan.Tasks {
		if _, err := os.Stat(filepath.Join(root, t.SpecFile)); err != nil {
			errs = append(errs, fmt.Errorf("task %q: spec file missing: %w", t.ID, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("the drafted plan needs fixing by hand (or rerun with -force):\n%w", err)
	}

	fmt.Fprintf(out, "%s\n\nDrafted %d slices (cost $%.2f). Review .orchestrator/plan.json and .orchestrator/specs/, then commit and push them to %s before `run`.\n",
		res.Text, len(plan.Tasks), res.CostUSD, cfg.BaseBranch)
	return nil
}
