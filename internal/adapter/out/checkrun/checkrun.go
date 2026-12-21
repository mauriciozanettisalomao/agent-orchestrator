// Package checkrun runs the commands of the config through `sh -c`: the
// slice checks (on code the agent wrote) and the preflight commands.
package checkrun

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/platform/childenv"
)

var _ out.CheckRunner = (*Runner)(nil)

// preflightTimeout bounds each preflight command: they only probe the
// environment (a daemon, a login), so a minute is plenty.
const preflightTimeout = time.Minute

// Runner runs check and preflight commands.
type Runner struct {
	timeout time.Duration // per check command; 0 means no limit
}

// Run runs commands in dir in order and stops at the first failure. The check
// commands run code the agent wrote, so their environment has no secrets
// (childenv). The report is the checks log: "$ <cmd>\n<output>\n" for each
// command, then "FAILED (<check>): <err>\n" after the one that failed.
func (r *Runner) Run(ctx context.Context, dir string, commands []domain.CheckCommand) domain.CheckReport {
	var report strings.Builder
	for _, c := range commands {
		cctx, cancel := ctx, context.CancelFunc(func() {})
		if r.timeout > 0 {
			cctx, cancel = context.WithTimeout(ctx, r.timeout)
		}
		cmd := exec.CommandContext(cctx, "sh", "-c", c.Command)
		cmd.Dir = dir
		cmd.Env = childenv.Environ()
		cmd.WaitDelay = 10 * time.Second
		output, err := cmd.CombinedOutput()
		cancel()
		fmt.Fprintf(&report, "$ %s\n%s\n", c.Command, output)
		if err != nil {
			fmt.Fprintf(&report, "FAILED (%s): %v\n", c.Check, err)
			return domain.CheckReport{Passed: false, Output: report.String()}
		}
	}
	return domain.CheckReport{Passed: true, Output: report.String()}
}

// Preflight runs commands in dir, each with a one-minute timeout, and fails on
// the first one that fails, with the tail of its output. Preflight commands
// are the owner's own (from config.json) and run with the full environment,
// as they always have.
func (r *Runner) Preflight(ctx context.Context, dir string, commands []string) error {
	for _, command := range commands {
		cctx, cancel := context.WithTimeout(ctx, preflightTimeout)
		cmd := exec.CommandContext(cctx, "sh", "-c", command)
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("environment not ready, nothing was done: preflight %q failed: %w\n%s", command, err, tail(string(output), 2000))
		}
	}
	return nil
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// Option configures a Runner.
type Option func(*Runner)

// WithTimeout bounds each check command (check_timeout_minutes).
func WithTimeout(d time.Duration) Option { return func(r *Runner) { r.timeout = d } }

// New returns a check runner.
func New(opts ...Option) *Runner {
	r := &Runner{}
	for _, opt := range opts {
		opt(r)
	}
	return r
}
