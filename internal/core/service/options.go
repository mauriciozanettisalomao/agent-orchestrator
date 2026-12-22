// Package service implements the use cases (the driving ports of
// internal/core/port/in): init, split, run, retry and reset. Each service gets
// its driven ports through the With… options and uses them only through the
// interfaces of internal/core/port/out.
package service

import (
	"log/slog"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

// ports are the driven ports and settings a service may use. Each service
// reads only the ones it needs. No constructor checks that an option was
// given: a missing one is a wiring bug, caught by the command's own test.
type ports struct {
	root       string // the repository root, as the adapters understand it
	configs    out.ConfigStorer
	plans      out.PlanReader
	stateStore out.StateStorer
	locker     out.Locker
	docs       out.DocumentReader
	logs       out.LogStorer
	worktrees  out.Worktreer
	agent      out.Coder
	git        out.RepoManager
	gh         out.PullRequester
	checks     out.CheckRunner
	log        *slog.Logger
}

// Option sets one port (or setting) of a service.
type Option func(*ports)

// WithRoot sets the repository root: the directory the planner runs in, and
// preflight and the git status of split run in. The core passes it to the
// ports as is and never opens it.
func WithRoot(dir string) Option { return func(p *ports) { p.root = dir } }

// WithConfigStorer sets where the config is read and created.
func WithConfigStorer(s out.ConfigStorer) Option { return func(p *ports) { p.configs = s } }

// WithPlanReader sets where the plan is read.
func WithPlanReader(r out.PlanReader) Option { return func(p *ports) { p.plans = r } }

// WithStateStorer sets where the slices' state is loaded and saved.
func WithStateStorer(s out.StateStorer) Option { return func(p *ports) { p.stateStore = s } }

// WithLocker sets the run lock.
func WithLocker(l out.Locker) Option { return func(p *ports) { p.locker = l } }

// WithDocumentReader sets where the design document, split notes and specs are read.
func WithDocumentReader(r out.DocumentReader) Option { return func(p *ports) { p.docs = r } }

// WithLogStorer sets where the per-attempt logs are written.
func WithLogStorer(s out.LogStorer) Option { return func(p *ports) { p.logs = s } }

// WithWorktreer sets where each slice's worktree lives.
func WithWorktreer(w out.Worktreer) Option { return func(p *ports) { p.worktrees = w } }

// WithCoder sets the coding agent. The service sets the allowed tools on
// every request.
func WithCoder(c out.Coder) Option { return func(p *ports) { p.agent = c } }

// WithRepoManager sets git.
func WithRepoManager(r out.RepoManager) Option { return func(p *ports) { p.git = r } }

// WithPullRequester sets the code host.
func WithPullRequester(r out.PullRequester) Option { return func(p *ports) { p.gh = r } }

// WithCheckRunner sets what runs the checks and preflight.
func WithCheckRunner(r out.CheckRunner) Option { return func(p *ports) { p.checks = r } }

// WithLogger sets the logger the service reports its progress to.
func WithLogger(l *slog.Logger) Option { return func(p *ports) { p.log = l } }

func newPorts(opts []Option) ports {
	var p ports
	for _, opt := range opts {
		opt(&p)
	}
	return p
}
