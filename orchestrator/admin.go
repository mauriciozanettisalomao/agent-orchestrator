package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/git"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
	"github.com/mauriciozanettisalomao/agent-orchestrator/store"
)

// Init writes config.json from a preset, and the .gitignore entries.
func Init(root string, opts in.InitOptions) error {
	ws := Workspace{Root: root}
	if _, err := os.Stat(ws.ConfigPath()); err == nil {
		return fmt.Errorf("%s already exists", ws.ConfigPath())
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
	if err := os.MkdirAll(ws.SpecsDir(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(toConfigFile(cfg), "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(ws.ConfigPath(), append(data, '\n'), 0o644); err != nil {
		return err
	}
	return ensureGitignore(filepath.Join(root, ".gitignore"))
}

func ensureGitignore(path string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	have := strings.Split(string(data), "\n")
	var add []string
	for _, line := range gitignored {
		if !slices.Contains(have, line) {
			add = append(add, line)
		}
	}
	if len(add) == 0 {
		return nil
	}
	content := string(data)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += "# agent-orchestrator\n" + strings.Join(add, "\n") + "\n"
	return os.WriteFile(path, []byte(content), 0o644)
}

func Status(root string, w io.Writer) error {
	ws := Workspace{Root: root}
	plan, err := loadPlan(ws.PlanPath())
	if err != nil {
		return err
	}
	states, err := store.Load(ws.StatePath())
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
	ws := Workspace{Root: root}
	unlock, err := store.Lock(ws.LockPath())
	if err != nil {
		return err
	}
	defer unlock()
	states, err := store.Load(ws.StatePath())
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
	return store.Save(ws.StatePath(), states)
}

// Reset sends a slice back to pending with nothing left of its earlier work:
// its worktree and local branch are removed and its pull request forgotten.
// It does not touch GitHub: close an open pull request there first.
func Reset(ctx context.Context, root, id string) error {
	ws := Workspace{Root: root}
	unlock, err := store.Lock(ws.LockPath())
	if err != nil {
		return err
	}
	defer unlock()
	states, err := store.Load(ws.StatePath())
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
	repo := git.Repo{Dir: root}
	if err := repo.RemoveWorktree(ctx, ws.WorktreePath(id)); err != nil {
		return fmt.Errorf("remove worktree: %w", err)
	}
	if branch != "" {
		if err := repo.DeleteBranch(ctx, branch); err != nil {
			return fmt.Errorf("delete branch %s: %w", branch, err)
		}
	}
	return store.Save(ws.StatePath(), states)
}
