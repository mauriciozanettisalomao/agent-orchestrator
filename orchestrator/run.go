package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/agent"
	"github.com/mauriciozanettisalomao/agent-orchestrator/git"
	"github.com/mauriciozanettisalomao/agent-orchestrator/github"
	"github.com/mauriciozanettisalomao/agent-orchestrator/store"
	"github.com/mauriciozanettisalomao/agent-orchestrator/task"
)

type runner struct {
	ws     Workspace
	cfg    Config
	plan   task.Plan
	states map[string]*task.State
	git    git.Repo
	gh     github.Client
	agent  agent.Claude
	log    *slog.Logger
}

// Run does one unit of work and returns:
//  1. record merged or closed pull requests;
//  2. resume a slice a previous run left half done;
//  3. or address new review feedback on one open pull request;
//  4. or implement the next ready slice and open its pull request.
//
// Every step saves state before and after, so killing a run at any point is
// safe: the next run picks up where it stopped.
func Run(ctx context.Context, root, token string, log *slog.Logger) error {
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
	if err := preflight(ctx, root, cfg); err != nil {
		return err
	}
	plan, err := task.LoadPlan(ws.PlanPath())
	if err != nil {
		return fmt.Errorf("load plan (run `orchestrator split` first?): %w", err)
	}
	if err := plan.Validate(cfg.Checks); err != nil {
		return fmt.Errorf("plan.json is invalid:\n%w", err)
	}
	states, err := store.Load(ws.StatePath())
	if err != nil {
		return err
	}
	gh, err := github.New(cfg.GitHubRepo, token)
	if err != nil {
		return err
	}
	r := &runner{
		ws: ws, cfg: cfg, plan: plan, states: states,
		git:   git.Repo{Dir: root},
		gh:    gh,
		agent: newAgent(cfg, cfg.Agent.AllowedTools),
		log:   log,
	}
	return r.run(ctx)
}

func newAgent(cfg Config, tools []string) agent.Claude {
	return agent.Claude{
		Binary:       cfg.Agent.Binary,
		Model:        cfg.Agent.Model,
		AllowedTools: tools,
		MaxBudgetUSD: cfg.Agent.MaxBudgetUSD,
		Timeout:      time.Duration(cfg.Agent.TimeoutMinutes) * time.Minute,
		IdleTimeout:  time.Duration(cfg.Agent.IdleTimeoutMinutes) * time.Minute,
		Env:          agentEnv(),
	}
}

func (r *runner) run(ctx context.Context) error {
	if err := r.git.Fetch(ctx, r.cfg.Remote); err != nil {
		return err
	}
	if err := r.reconcile(ctx); err != nil {
		return err
	}

	for _, spec := range r.plan.Tasks {
		switch r.state(spec.ID).Status {
		case task.StatusImplementing:
			r.log.Info("resuming interrupted implementation", "task", spec.ID)
			return r.implement(ctx, spec)
		case task.StatusRevising:
			r.log.Info("resuming interrupted revision", "task", spec.ID)
			return r.revise(ctx, spec)
		}
	}

	open := 0
	for _, spec := range r.plan.Tasks {
		st := r.state(spec.ID)
		if st.Status != task.StatusPROpen {
			continue
		}
		open++
		fb, err := r.fetchFeedback(ctx, st, func(id int64) bool { return !slices.Contains(st.HandledReviewIDs, id) })
		if err != nil {
			return err
		}
		if len(fb.Reviews) > 0 {
			st.PendingReviewIDs = fb.IDs()
			st.Attempts = 0
			st.SessionID = ""
			if err := st.MoveTo(task.StatusRevising, time.Now()); err != nil {
				return err
			}
			if err := r.save(); err != nil {
				return err
			}
			r.log.Info("new review feedback", "task", spec.ID, "pr", st.PRURL, "reviews", len(fb.Reviews))
			return r.revise(ctx, spec)
		}
	}

	if open >= r.cfg.MaxOpenPRs {
		r.log.Info("waiting for review", "open_prs", open)
		return nil
	}
	spec, ok := r.plan.Next(r.states)
	if !ok {
		r.log.Info("nothing is ready", "summary", r.summary())
		return nil
	}
	return r.implement(ctx, spec)
}

// reconcile records what happened on GitHub since the last run.
func (r *runner) reconcile(ctx context.Context) error {
	for _, spec := range r.plan.Tasks {
		st := r.states[spec.ID]
		if st == nil || st.PRNumber == 0 || (st.Status != task.StatusPROpen && st.Status != task.StatusNeedsHuman) {
			continue
		}
		pr, err := r.gh.GetPR(ctx, st.PRNumber)
		if err != nil {
			return err
		}
		switch {
		case pr.Merged():
			if err := st.MoveTo(task.StatusMerged, time.Now()); err != nil {
				return err
			}
			st.LastError = ""
			if err := r.save(); err != nil {
				return err
			}
			r.log.Info("merged", "task", spec.ID, "pr", st.PRURL)
			if err := r.git.RemoveWorktree(ctx, r.ws.WorktreePath(spec.ID)); err != nil {
				r.log.Warn("could not remove worktree", "task", spec.ID, "err", err)
			}
		case pr.State == "closed" && st.Status == task.StatusPROpen:
			if err := st.Fail("pull request closed without merging: reopen it and run retry, or edit the plan", time.Now()); err != nil {
				return err
			}
			if err := r.save(); err != nil {
				return err
			}
			r.log.Warn("pull request closed without merging", "task", spec.ID, "pr", st.PRURL)
		}
	}
	return nil
}

func (r *runner) implement(ctx context.Context, spec task.Spec) error {
	st := r.state(spec.ID)
	if st.Status == task.StatusPending {
		st.Branch = task.BranchName(spec)
		st.Attempts = 0
		st.SessionID = ""
		st.AgentReply = ""
		if err := st.MoveTo(task.StatusImplementing, time.Now()); err != nil {
			return err
		}
		if err := r.save(); err != nil {
			return err
		}
	}
	log := r.log.With("task", spec.ID, "branch", st.Branch)
	wt := r.ws.WorktreePath(spec.ID)
	if err := r.git.EnsureWorktree(ctx, wt, st.Branch, r.cfg.Remote, r.cfg.BaseBranch); err != nil {
		return r.fail(ctx, st, err)
	}
	specText, err := readSpec(wt, spec)
	if err != nil {
		return r.fail(ctx, st, err)
	}

	log.Info("implementing", "worktree", wt)
	description, err := r.greenReply(ctx, st, spec, wt, implementPrompt(r.cfg, spec, specText), phaseImplement)
	if err != nil {
		return r.fail(ctx, st, err)
	}
	commits, err := r.publishBranch(ctx, st, wt, fmt.Sprintf("%s: %s", spec.ID, spec.Title))
	if err != nil {
		return r.fail(ctx, st, err)
	}
	if commits == 0 {
		return r.fail(ctx, st, errors.New("the agent finished without changing any file"))
	}

	pr, found, err := r.gh.FindOpenPR(ctx, st.Branch)
	if err != nil {
		return err // transient; the task stays implementing and the next run retries
	}
	if !found {
		pr, err = r.gh.CreatePR(ctx, github.NewPR{
			Title: fmt.Sprintf("[%s] %s", spec.ID, spec.Title),
			Head:  st.Branch,
			Base:  r.cfg.BaseBranch,
			Body:  prBody(spec, st, description),
			Draft: r.cfg.DraftPRs,
		})
		if err != nil {
			return err
		}
	}
	st.PRNumber, st.PRURL = pr.Number, pr.HTMLURL
	st.AgentReply = ""
	if err := st.MoveTo(task.StatusPROpen, time.Now()); err != nil {
		return err
	}
	if err := r.save(); err != nil {
		return err
	}
	log.Info("pull request ready for review", "pr", pr.HTMLURL, "cost_usd", fmt.Sprintf("%.2f", st.CostUSD))
	return nil
}

func (r *runner) revise(ctx context.Context, spec task.Spec) error {
	st := r.state(spec.ID)
	log := r.log.With("task", spec.ID, "pr", st.PRURL)
	fb, err := r.fetchFeedback(ctx, st, func(id int64) bool { return slices.Contains(st.PendingReviewIDs, id) })
	if err != nil {
		return err
	}
	if len(fb.Reviews) == 0 { // the reviews were deleted or dismissed meanwhile
		st.PendingReviewIDs = nil
		if err := st.MoveTo(task.StatusPROpen, time.Now()); err != nil {
			return err
		}
		return r.save()
	}

	wt := r.ws.WorktreePath(spec.ID)
	if err := r.git.EnsureWorktree(ctx, wt, st.Branch, r.cfg.Remote, r.cfg.BaseBranch); err != nil {
		return r.fail(ctx, st, err)
	}
	// Bring in anything pushed to the branch by hand since the last run.
	if err := r.git.FastForward(ctx, wt, r.cfg.Remote+"/"+st.Branch); err != nil {
		return r.fail(ctx, st, fmt.Errorf("branch diverged from %s/%s; reconcile %s by hand, then retry: %w", r.cfg.Remote, st.Branch, wt, err))
	}
	specText, err := readSpec(wt, spec)
	if err != nil {
		return r.fail(ctx, st, err)
	}

	log.Info("addressing review feedback", "reviews", len(fb.Reviews))
	reply, err := r.greenReply(ctx, st, spec, wt, revisePrompt(r.cfg, spec, specText, st.PRNumber, fb), phaseRevise)
	if err != nil {
		return r.fail(ctx, st, err)
	}
	if _, err := r.publishBranch(ctx, st, wt, fmt.Sprintf("%s: address review", spec.ID)); err != nil {
		return r.fail(ctx, st, err)
	}
	if err := r.gh.Comment(ctx, st.PRNumber, reply+"\n\n🤖 agent-orchestrator"); err != nil {
		return err // transient; the task stays revising and the next run only retries the comment
	}
	st.HandledReviewIDs = append(st.HandledReviewIDs, st.PendingReviewIDs...)
	st.PendingReviewIDs = nil
	st.AgentReply = ""
	if err := st.MoveTo(task.StatusPROpen, time.Now()); err != nil {
		return err
	}
	if err := r.save(); err != nil {
		return err
	}
	log.Info("review addressed", "cost_usd", fmt.Sprintf("%.2f", st.CostUSD))
	return nil
}

const (
	phaseImplement = "implement"
	phaseRevise    = "revise"
)

// greenReply returns the agent's reply for a phase whose checks passed. It
// runs the agent only if no earlier run got that far: after the checks pass
// the reply is saved, so a failed push or GitHub call is retried on its own.
func (r *runner) greenReply(ctx context.Context, st *task.State, spec task.Spec, wt, prompt, phase string) (string, error) {
	if st.AgentReply != "" {
		r.log.Info("checks passed in an earlier run; publishing only", "task", spec.ID, "phase", phase)
		return st.AgentReply, nil
	}
	reply, err := r.agentUntilGreen(ctx, st, spec, wt, prompt, phase)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(reply) == "" {
		reply = "_The agent returned no description._"
	}
	st.AgentReply = reply
	return reply, r.save()
}

// agentUntilGreen runs the agent, then the checks, feeding failures back into
// the same conversation until they pass or attempts run out. An agent error
// that left a session behind (a dropped connection, a budget cap) also costs
// an attempt and resumes that session. It returns the agent's last reply.
func (r *runner) agentUntilGreen(ctx context.Context, st *task.State, spec task.Spec, wt, prompt, phase string) (string, error) {
	if st.SessionID != "" { // a previous run was interrupted mid-conversation
		prompt = continuePrompt(phase)
	}
	for {
		if st.Attempts >= r.cfg.MaxAttempts {
			return "", fmt.Errorf("no green result after %d attempts; logs in %s", st.Attempts, r.ws.LogsDir())
		}
		st.Attempts++
		if err := r.save(); err != nil {
			return "", err
		}
		log := r.log.With("task", spec.ID, "phase", phase, "attempt", st.Attempts)
		log.Info("agent attempt", "resume", st.SessionID != "")

		res, err := r.runAgent(ctx, log, spec.ID, phase, st.Attempts, agent.Request{
			Dir: wt, Prompt: prompt, ResumeSession: st.SessionID,
			OnSession: func(id string) {
				st.SessionID = id // saved now, so a crash mid-attempt can resume it
				if err := r.save(); err != nil {
					log.Warn("could not save the session id", "err", err)
				}
			},
		})
		st.CostUSD += res.CostUSD
		if res.SessionID != "" {
			st.SessionID = res.SessionID
		}
		if saveErr := r.save(); saveErr != nil {
			return "", saveErr
		}
		if err != nil {
			var limit *agent.UsageLimitError
			if errors.As(err, &limit) {
				// Not the slice's fault: give the attempt back and keep the session,
				// so the next run after the reset resumes where this one stopped.
				st.Attempts--
				if saveErr := r.save(); saveErr != nil {
					return "", errors.Join(err, saveErr)
				}
				return "", err
			}
			if ctx.Err() != nil || st.SessionID == "" {
				return "", fmt.Errorf("agent attempt %d: %w", st.Attempts, err)
			}
			log.Warn("agent attempt failed; resuming its session", "err", err)
			prompt = continuePrompt(phase)
			continue
		}

		ok, report := r.runChecks(ctx, wt, spec.Checks)
		r.writeLog(spec.ID, phase, st.Attempts, "checks.log", []byte(report))
		if ok {
			log.Info("checks passed")
			st.SessionID = "" // the phase is done; the next one starts fresh (saved by greenReply)
			return res.Text, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		log.Warn("checks failed")
		prompt = fixPrompt(tailString(report, 12000), phase)
	}
}

// runAgent runs one agent turn, writing its transcript to the logs as it goes
// and logging every tool call.
func (r *runner) runAgent(ctx context.Context, log *slog.Logger, id, phase string, attempt int, req agent.Request) (agent.Result, error) {
	transcript, path := r.openLog(id, phase, attempt, "agent.jsonl")
	if transcript != nil {
		defer transcript.Close()
		req.Transcript = transcript
		log.Info("agent transcript", "file", path)
	}
	req.OnToolUse = func(tool, detail string) {
		log.Info("tool", "name", tool, "detail", detail)
	}
	res, err := r.agent.Run(ctx, req)
	log.Info("agent finished", "subtype", res.Subtype, "turns", res.Turns, "cost_usd", fmt.Sprintf("%.2f", res.CostUSD))
	if len(res.DeniedTools) > 0 {
		log.Warn("agent was denied tools outside its allowlist", "tools", res.DeniedTools)
	}
	return res, err
}

func preflight(ctx context.Context, dir string, cfg Config) error {
	for _, command := range cfg.Preflight {
		cctx, cancel := context.WithTimeout(ctx, time.Minute)
		cmd := exec.CommandContext(cctx, "sh", "-c", command)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("environment not ready, nothing was done: preflight %q failed: %w\n%s", command, err, tailString(string(out), 2000))
		}
	}
	return nil
}

func (r *runner) runChecks(ctx context.Context, dir string, names []string) (bool, string) {
	var report strings.Builder
	timeout := time.Duration(r.cfg.CheckTimeoutMinutes) * time.Minute
	for _, name := range names {
		for _, command := range r.cfg.Checks[name] {
			cctx, cancel := context.WithTimeout(ctx, timeout)
			cmd := exec.CommandContext(cctx, "sh", "-c", command)
			cmd.Dir = dir
			cmd.Env = agentEnv()
			cmd.WaitDelay = 10 * time.Second
			out, err := cmd.CombinedOutput()
			cancel()
			fmt.Fprintf(&report, "$ %s\n%s\n", command, out)
			if err != nil {
				fmt.Fprintf(&report, "FAILED (%s): %v\n", name, err)
				return false, report.String()
			}
		}
	}
	return true, report.String()
}

// publishBranch commits whatever the agent left, refuses changes to protected
// paths, and pushes if the remote branch is missing or behind. It is safe to
// call again after a partial failure. It returns how many commits the branch
// has over the base branch: 0 means the slice changed nothing.
func (r *runner) publishBranch(ctx context.Context, st *task.State, wt, message string) (int, error) {
	paths, err := r.git.ChangedPaths(ctx, wt)
	if err != nil {
		return 0, err
	}
	if len(paths) > 0 {
		if err := r.git.CommitAll(ctx, wt, message); err != nil {
			return 0, err
		}
	}
	base := r.cfg.Remote + "/" + r.cfg.BaseBranch
	commits, err := r.git.CommitsAhead(ctx, wt, base)
	if err != nil || commits == 0 {
		return 0, err
	}
	names, err := r.git.DiffNames(ctx, wt, base+"...HEAD")
	if err != nil {
		return 0, err
	}
	var touched []string
	for _, n := range names {
		for _, p := range r.cfg.ProtectedPaths {
			if strings.HasPrefix(n, p) {
				touched = append(touched, n)
			}
		}
	}
	if len(touched) > 0 {
		return 0, fmt.Errorf("nothing pushed: the change touches protected paths %v; undo them in %s, then retry", touched, wt)
	}
	remoteBranch := r.cfg.Remote + "/" + st.Branch
	if r.git.RefExists(ctx, "refs/remotes/"+remoteBranch) {
		unpushed, err := r.git.CommitsAhead(ctx, wt, remoteBranch)
		if err != nil {
			return 0, err
		}
		if unpushed == 0 {
			return commits, nil // pushed by an earlier run
		}
	}
	return commits, r.git.Push(ctx, wt, r.cfg.Remote, st.Branch)
}

func (r *runner) fetchFeedback(ctx context.Context, st *task.State, include func(int64) bool) (feedback, error) {
	reviews, err := r.gh.ListReviews(ctx, st.PRNumber)
	if err != nil {
		return feedback{}, err
	}
	comments, err := r.gh.ListReviewComments(ctx, st.PRNumber)
	if err != nil {
		return feedback{}, err
	}
	return selectFeedback(reviews, comments, r.cfg.Reviewers, include), nil
}

// fail stops the task for a human, unless the run was interrupted or the
// usage limit was reached: then the task keeps its status and the next run
// resumes it.
func (r *runner) fail(ctx context.Context, st *task.State, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	var limit *agent.UsageLimitError
	if errors.As(cause, &limit) {
		return fmt.Errorf("task %s paused, run again after the limit resets: %w", st.ID, cause)
	}
	if err := st.Fail(cause.Error(), time.Now()); err != nil {
		return errors.Join(cause, err)
	}
	if err := r.save(); err != nil {
		return errors.Join(cause, err)
	}
	return fmt.Errorf("task %s needs a human: %w", st.ID, cause)
}

func (r *runner) state(id string) *task.State {
	st, ok := r.states[id]
	if !ok {
		st = &task.State{ID: id, Status: task.StatusPending, UpdatedAt: time.Now()}
		r.states[id] = st
	}
	return st
}

func (r *runner) save() error {
	return store.Save(r.ws.StatePath(), r.states)
}

func (r *runner) summary() string {
	counts := map[task.Status]int{}
	for _, spec := range r.plan.Tasks {
		counts[r.state(spec.ID).Status]++
	}
	var parts []string
	for _, s := range []task.Status{task.StatusMerged, task.StatusPROpen, task.StatusNeedsHuman, task.StatusPending} {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", s, counts[s]))
		}
	}
	return strings.Join(parts, " ")
}

func (r *runner) logPath(id, phase string, attempt int, name string) (string, error) {
	if err := os.MkdirAll(r.ws.LogsDir(), 0o700); err != nil {
		return "", err
	}
	file := fmt.Sprintf("%s-%s-%s-%d-%s", time.Now().UTC().Format("20060102T150405Z"), id, phase, attempt, name)
	return filepath.Join(r.ws.LogsDir(), file), nil
}

// openLog returns nil when the log cannot be created: logs never stop a run.
func (r *runner) openLog(id, phase string, attempt int, name string) (*os.File, string) {
	path, err := r.logPath(id, phase, attempt, name)
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			return f, path
		}
	}
	r.log.Warn("could not create log", "err", err)
	return nil, ""
}

func (r *runner) writeLog(id, phase string, attempt int, name string, data []byte) {
	path, err := r.logPath(id, phase, attempt, name)
	if err == nil {
		err = os.WriteFile(path, data, 0o600)
	}
	if err != nil {
		r.log.Warn("could not write log", "err", err)
	}
}

// readSpec reads the spec from the worktree, that is, as committed on the base
// branch: the plan and specs must be merged before slices can use them.
func readSpec(wt string, spec task.Spec) (string, error) {
	data, err := os.ReadFile(filepath.Join(wt, spec.SpecFile))
	if err != nil {
		return "", fmt.Errorf("spec %s is not on the base branch (commit and push .orchestrator/ first): %w", spec.SpecFile, err)
	}
	return string(data), nil
}

func tailString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
