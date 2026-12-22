package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

var _ in.Runner = (*Runner)(nil)

// Runner does one unit of work per call and returns.
//
// Example: plan 1.1 → 1.2 → 1.3, max_open_prs 1.
//
//	state before                     what Run does
//	1.1 pr_open, PR merged on GitHub → reconcile: 1.1 merged, worktree removed
//	1.2 implementing (killed run)    → resumes 1.2 in its saved session; nothing else this call
//	1.2 pr_open, new review by owner → moves 1.2 to revising, agent addresses it, replies, back to pr_open
//	1.2 pr_open, no new review       → 1 open PR = max_open_prs: logs "waiting for review", returns
//	1.2 merged, 1.3 pending          → implements 1.3: agent, checks fail, agent again, checks pass,
//	                                   commit, push, PR
//	agent hits the usage limit       → returns; status, attempts and session unchanged
//
// Before any of it, Run takes the lock ("run"), loads the config, runs
// preflight in the repository root, and loads and validates the plan and the
// state. Every step saves state before and after, so killing a run at any
// point is safe: the next run picks up where it stopped.
//
// Ports: Locker, ConfigStorer, CheckRunner, PlanReader, StateStorer,
// DocumentReader, LogStorer, Worktreer, RepoManager, PullRequester, Coder,
// Logger; WithRoot is where preflight runs.
type Runner struct {
	ports
}

// runCall is one Run: the config, plan and state it loaded, over the
// Runner's ports.
type runCall struct {
	*Runner
	cfg    domain.Config
	plan   domain.Plan
	states map[string]*domain.State
}

// Run does one unit of work and returns:
//  1. record merged or closed pull requests;
//  2. resume a slice a previous run left half done;
//  3. or address new review feedback on one open pull request;
//  4. or implement the next ready slice and open its pull request.
func (s *Runner) Run(ctx context.Context) error {
	unlock, err := s.locker.Lock("run", nil)
	if err != nil {
		return err
	}
	defer unlock()

	cfg, err := s.configs.Load()
	if err != nil {
		return err
	}
	if err := s.checks.Preflight(ctx, s.root, cfg.Preflight); err != nil {
		return err
	}
	plan, err := s.plans.Read()
	if err != nil {
		return fmt.Errorf("load plan (run `orchestrator split` first?): %w", err)
	}
	if err := plan.Validate(cfg.Checks); err != nil {
		return fmt.Errorf("plan.json is invalid:\n%w", err)
	}
	states, err := s.stateStore.Load()
	if err != nil {
		return err
	}
	r := &runCall{Runner: s, cfg: cfg, plan: plan, states: states}
	return r.run(ctx)
}

func (r *runCall) run(ctx context.Context) error {
	if err := r.git.Fetch(ctx, r.cfg.Remote); err != nil {
		return err
	}
	if err := r.reconcile(ctx); err != nil {
		return err
	}

	for _, spec := range r.plan.Tasks {
		switch r.state(spec.ID).Status {
		case domain.StatusImplementing:
			r.log.Info("resuming interrupted implementation", "task", spec.ID)
			return r.implement(ctx, spec)
		case domain.StatusRevising:
			r.log.Info("resuming interrupted revision", "task", spec.ID)
			return r.revise(ctx, spec)
		}
	}

	open := 0
	for _, spec := range r.plan.Tasks {
		st := r.state(spec.ID)
		if st.Status != domain.StatusPROpen {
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
			if err := st.MoveTo(domain.StatusRevising, time.Now()); err != nil {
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
func (r *runCall) reconcile(ctx context.Context) error {
	for _, spec := range r.plan.Tasks {
		st := r.states[spec.ID]
		if st == nil || st.PRNumber == 0 || (st.Status != domain.StatusPROpen && st.Status != domain.StatusNeedsHuman) {
			continue
		}
		pr, err := r.gh.GetPR(ctx, st.PRNumber)
		if err != nil {
			return err
		}
		switch {
		case pr.Merged:
			if err := st.MoveTo(domain.StatusMerged, time.Now()); err != nil {
				return err
			}
			st.LastError = ""
			if err := r.save(); err != nil {
				return err
			}
			r.log.Info("merged", "task", spec.ID, "pr", st.PRURL)
			if err := r.git.RemoveWorktree(ctx, r.worktrees.Path(spec.ID)); err != nil {
				r.log.Warn("could not remove worktree", "task", spec.ID, "err", err)
			}
		case pr.State == "closed" && st.Status == domain.StatusPROpen:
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

func (r *runCall) implement(ctx context.Context, spec domain.Spec) error {
	st := r.state(spec.ID)
	if st.Status == domain.StatusPending {
		st.Branch = domain.BranchName(spec)
		st.Attempts = 0
		st.SessionID = ""
		st.AgentReply = ""
		if err := st.MoveTo(domain.StatusImplementing, time.Now()); err != nil {
			return err
		}
		if err := r.save(); err != nil {
			return err
		}
	}
	log := r.log.With("task", spec.ID, "branch", st.Branch)
	wt := r.worktrees.Path(spec.ID)
	if err := r.git.EnsureWorktree(ctx, wt, st.Branch, r.cfg.Remote, r.cfg.BaseBranch); err != nil {
		return r.fail(ctx, st, err)
	}
	specText, err := r.readSpec(wt, spec)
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
		pr, err = r.gh.CreatePR(ctx, domain.NewPullRequest{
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
	st.PRNumber, st.PRURL = pr.Number, pr.URL
	st.AgentReply = ""
	if err := st.MoveTo(domain.StatusPROpen, time.Now()); err != nil {
		return err
	}
	if err := r.save(); err != nil {
		return err
	}
	log.Info("pull request ready for review", "pr", pr.URL, "cost_usd", fmt.Sprintf("%.2f", st.CostUSD))
	return nil
}

func (r *runCall) revise(ctx context.Context, spec domain.Spec) error {
	st := r.state(spec.ID)
	log := r.log.With("task", spec.ID, "pr", st.PRURL)
	fb, err := r.fetchFeedback(ctx, st, func(id int64) bool { return slices.Contains(st.PendingReviewIDs, id) })
	if err != nil {
		return err
	}
	if len(fb.Reviews) == 0 { // the reviews were deleted or dismissed meanwhile
		st.PendingReviewIDs = nil
		if err := st.MoveTo(domain.StatusPROpen, time.Now()); err != nil {
			return err
		}
		return r.save()
	}

	wt := r.worktrees.Path(spec.ID)
	if err := r.git.EnsureWorktree(ctx, wt, st.Branch, r.cfg.Remote, r.cfg.BaseBranch); err != nil {
		return r.fail(ctx, st, err)
	}
	// Bring in anything pushed to the branch by hand since the last run.
	if err := r.git.FastForward(ctx, wt, r.cfg.Remote+"/"+st.Branch); err != nil {
		return r.fail(ctx, st, fmt.Errorf("branch diverged from %s/%s; reconcile %s by hand, then retry: %w", r.cfg.Remote, st.Branch, wt, err))
	}
	specText, err := r.readSpec(wt, spec)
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
	if err := st.MoveTo(domain.StatusPROpen, time.Now()); err != nil {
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
func (r *runCall) greenReply(ctx context.Context, st *domain.State, spec domain.Spec, wt, prompt, phase string) (string, error) {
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
func (r *runCall) agentUntilGreen(ctx context.Context, st *domain.State, spec domain.Spec, wt, prompt, phase string) (string, error) {
	if st.SessionID != "" { // a previous run was interrupted mid-conversation
		prompt = continuePrompt(phase)
	}
	for {
		if st.Attempts >= r.cfg.MaxAttempts {
			return "", fmt.Errorf("no green result after %d attempts; logs in %s", st.Attempts, r.logs.Dir())
		}
		st.Attempts++
		if err := r.save(); err != nil {
			return "", err
		}
		log := r.log.With("task", spec.ID, "phase", phase, "attempt", st.Attempts)
		log.Info("agent attempt", "resume", st.SessionID != "")

		res, err := r.runAgent(ctx, log, spec.ID, phase, st.Attempts, domain.CodeRequest{
			Dir: wt, Prompt: prompt, AllowedTools: r.cfg.Agent.AllowedTools, ResumeSession: st.SessionID,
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
			var limit *apperrors.UsageLimitError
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

		report := r.checks.Run(ctx, wt, r.cfg.CheckCommands(spec.Checks))
		r.writeLog(spec.ID, phase, st.Attempts, "checks.log", []byte(report.Output))
		if report.Passed {
			log.Info("checks passed")
			st.SessionID = "" // the phase is done; the next one starts fresh (saved by greenReply)
			return res.Text, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		log.Warn("checks failed")
		prompt = fixPrompt(tail(report.Output, 12000), phase)
	}
}

// runAgent runs one agent turn, writing its transcript to the logs as it goes
// and logging every tool call.
func (r *runCall) runAgent(ctx context.Context, log *slog.Logger, id, phase string, attempt int, req domain.CodeRequest) (domain.CodeResult, error) {
	transcript, file := r.openLog(id, phase, attempt, "agent.jsonl")
	if transcript != nil {
		defer transcript.Close()
		req.Transcript = transcript
		log.Info("agent transcript", "file", file)
	}
	req.OnToolUse = func(tool, detail string) {
		log.Info("tool", "name", tool, "detail", detail)
	}
	res, err := r.agent.Code(ctx, req)
	log.Info("agent finished", "subtype", res.Subtype, "turns", res.Turns, "cost_usd", fmt.Sprintf("%.2f", res.CostUSD))
	if len(res.DeniedTools) > 0 {
		log.Warn("agent was denied tools outside its allowlist", "tools", res.DeniedTools)
	}
	return res, err
}

// publishBranch commits whatever the agent left, refuses changes to protected
// paths, and pushes if the remote branch is missing or behind. It is safe to
// call again after a partial failure. It returns how many commits the branch
// has over the base branch: 0 means the slice changed nothing.
func (r *runCall) publishBranch(ctx context.Context, st *domain.State, wt, message string) (int, error) {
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

// fail stops the task for a human, unless the run was interrupted or the
// usage limit was reached: then the task keeps its status and the next run
// resumes it.
func (r *runCall) fail(ctx context.Context, st *domain.State, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	var limit *apperrors.UsageLimitError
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

// fetchFeedback reads a pull request's reviews and keeps the ones the agent
// must address (domain.SelectFeedback).
func (r *runCall) fetchFeedback(ctx context.Context, st *domain.State, include func(int64) bool) (domain.Feedback, error) {
	reviews, err := r.gh.ListReviews(ctx, st.PRNumber)
	if err != nil {
		return domain.Feedback{}, err
	}
	comments, err := r.gh.ListReviewComments(ctx, st.PRNumber)
	if err != nil {
		return domain.Feedback{}, err
	}
	return domain.SelectFeedback(reviews, comments, r.cfg.Reviewers, include), nil
}

func (r *runCall) state(id string) *domain.State {
	st, ok := r.states[id]
	if !ok {
		st = &domain.State{ID: id, Status: domain.StatusPending, UpdatedAt: time.Now()}
		r.states[id] = st
	}
	return st
}

func (r *runCall) save() error {
	return r.stateStore.Save(r.states)
}

func (r *runCall) summary() string {
	counts := map[domain.Status]int{}
	for _, spec := range r.plan.Tasks {
		counts[r.state(spec.ID).Status]++
	}
	var parts []string
	for _, s := range []domain.Status{domain.StatusMerged, domain.StatusPROpen, domain.StatusNeedsHuman, domain.StatusPending} {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", s, counts[s]))
		}
	}
	return strings.Join(parts, " ")
}

// logName is the file name of one attempt's log: <ts>-<id>-<phase>-<attempt>-<name>.
func logName(id, phase string, attempt int, name string) string {
	return fmt.Sprintf("%s-%s-%s-%d-%s", time.Now().UTC().Format("20060102T150405Z"), id, phase, attempt, name)
}

// openLog returns nil when the log cannot be created: logs never stop a run.
// It also returns the log's path, for the terminal.
func (r *runCall) openLog(id, phase string, attempt int, name string) (io.WriteCloser, string) {
	file := logName(id, phase, attempt, name)
	w, err := r.logs.Create(file)
	if err != nil {
		r.log.Warn("could not create log", "err", err)
		return nil, ""
	}
	return w, path.Join(r.logs.Dir(), file)
}

func (r *runCall) writeLog(id, phase string, attempt int, name string, data []byte) {
	w, err := r.logs.Create(logName(id, phase, attempt, name))
	if err == nil {
		_, err = w.Write(data)
		if closeErr := w.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		r.log.Warn("could not write log", "err", err)
	}
}

// tail returns the last n bytes of s, prefixed with "…" when s was cut, so the
// end of a long check output (where errors usually are) reaches the agent. It
// is pkg/truncate.Tail, which the core may not import (§3.1).
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// readSpec reads the spec from the worktree, that is, as committed on the base
// branch: the plan and specs must be merged before slices can use them.
func (r *runCall) readSpec(wt string, spec domain.Spec) (string, error) {
	doc, err := r.docs.Spec(wt, spec.SpecFile)
	if err != nil {
		return "", fmt.Errorf("spec %s is not on the base branch (commit and push .orchestrator/ first): %w", spec.SpecFile, err)
	}
	return doc.Content, nil
}

// NewRunner needs WithRoot, WithLocker, WithConfigStorer, WithCheckRunner,
// WithPlanReader, WithStateStorer, WithDocumentReader, WithLogStorer,
// WithWorktreer, WithRepoManager, WithPullRequester, WithCoder and WithLogger.
func NewRunner(opts ...Option) *Runner {
	return &Runner{ports: newPorts(opts)}
}
