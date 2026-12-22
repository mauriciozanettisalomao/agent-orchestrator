package orchestrator

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/filestore"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/gitcli"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

// Init writes config.json from a preset, and the .gitignore entries.
func Init(root string, opts in.InitOptions) error {
	return initialize(filestore.NewConfigStore(root), opts)
}

func initialize(configs out.ConfigStorer, opts in.InitOptions) error {
	if configs.Exists() {
		return fmt.Errorf("%s already exists", configs.Path())
	}
	if opts.Preset == "" {
		return fmt.Errorf("a preset is required (one of: %s)", strings.Join(domain.PresetNames(), ", "))
	}
	cfg, err := domain.PresetConfig(opts.Preset)
	if err != nil {
		return err
	}
	cfg.GitHubRepo = opts.GitHubRepo
	cfg.SDD = opts.SDD
	cfg.Reviewers = opts.Reviewers
	validate := cfg.Validate
	if opts.Preset == "none" {
		validate = cfg.ValidateWithoutChecks
	}
	if err := validate(); err != nil {
		return err
	}
	return configs.Create(cfg)
}

func Status(root string, w io.Writer) error {
	return status(filestore.NewPlanStore(root), filestore.NewStateStore(root), w)
}

func status(plans out.PlanReader, stateStore out.StateStorer, w io.Writer) error {
	plan, err := plans.Read()
	if err != nil {
		return err
	}
	states, err := stateStore.Load()
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tPR\tWAITING ON\tCOST\tTITLE")
	var total float64
	var problems []string
	for _, t := range plan.Tasks {
		st := states[t.ID]
		if st == nil {
			st = &domain.State{ID: t.ID, Status: domain.StatusPending}
		}
		total += st.CostUSD
		waiting := ""
		if st.Status == domain.StatusPending {
			waiting = strings.Join(plan.WaitingOn(t, states), ",")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t$%.2f\t%s\n", t.ID, st.Status, st.PRURL, waiting, st.CostUSD, t.Title)
		if st.LastError != "" {
			problems = append(problems, fmt.Sprintf("%s: %s", t.ID, st.LastError))
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(w, "\nTotal agent cost: $%.2f\n", total)
	for _, p := range problems {
		fmt.Fprintf(w, "\n%s\n", p)
	}
	return nil
}

func Retry(root, id string) error {
	return retry(filestore.NewRunLock(root), filestore.NewStateStore(root), id)
}

func retry(locker out.Locker, stateStore out.StateStorer, id string) error {
	unlock, err := locker.Lock("retry", []string{id})
	if err != nil {
		return err
	}
	defer unlock()
	states, err := stateStore.Load()
	if err != nil {
		return err
	}
	st, ok := states[id]
	if !ok {
		return fmt.Errorf("task %q has no state yet", id)
	}
	if err := st.Retry(time.Now()); err != nil {
		return err
	}
	return stateStore.Save(states)
}

// Reset sends a slice back to pending with nothing left of its earlier work:
// its worktree and local branch are removed and its pull request forgotten.
// It does not touch GitHub: close an open pull request there first.
func Reset(ctx context.Context, root, id string) error {
	return reset(ctx, filestore.NewRunLock(root), filestore.NewStateStore(root), gitcli.New(root), filestore.NewWorktrees(root), id)
}

func reset(ctx context.Context, locker out.Locker, stateStore out.StateStorer, repo out.RepoManager, worktrees out.Worktreer, id string) error {
	unlock, err := locker.Lock("reset", []string{id})
	if err != nil {
		return err
	}
	defer unlock()
	states, err := stateStore.Load()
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
	if err := repo.RemoveWorktree(ctx, worktrees.Path(id)); err != nil {
		return fmt.Errorf("remove worktree: %w", err)
	}
	if branch != "" {
		if err := repo.DeleteBranch(ctx, branch); err != nil {
			return fmt.Errorf("delete branch %s: %w", branch, err)
		}
	}
	return stateStore.Save(states)
}
