// Package orchestrator is the use case: draft a plan from a design document,
// then, one run at a time, implement slices and follow their pull requests.
// Each command builds the adapters it needs and uses them only through the
// driven ports (internal/core/port/out).
package orchestrator

import (
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/checkrun"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/claude"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

// orchestratorDir is the directory of the orchestrator's files, relative to
// the repository root, as git reports paths.
const orchestratorDir = ".orchestrator"

// newAgent builds the coding agent from the config, with the given tools.
func newAgent(cfg domain.Config, tools []string) out.Coder {
	return claude.New(
		claude.WithBinary(cfg.Agent.Binary),
		claude.WithModel(cfg.Agent.Model),
		claude.WithAllowedTools(tools),
		claude.WithMaxBudgetUSD(cfg.Agent.MaxBudgetUSD),
		claude.WithTimeout(time.Duration(cfg.Agent.TimeoutMinutes)*time.Minute),
		claude.WithIdleTimeout(time.Duration(cfg.Agent.IdleTimeoutMinutes)*time.Minute),
	)
}

// newCheckRunner builds the check runner from the config.
func newCheckRunner(cfg domain.Config) out.CheckRunner {
	return checkrun.New(checkrun.WithTimeout(time.Duration(cfg.CheckTimeoutMinutes) * time.Minute))
}
