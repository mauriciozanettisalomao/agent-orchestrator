package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Config is the human-owned settings of one target repository.
type Config struct {
	GitHubRepo string // owner/name
	Remote     string
	BaseBranch string
	// SDD is the design document, relative to the repository root. Only split
	// needs it; without it, the plan and the specs are written by hand.
	SDD string
	// Reviewers are the only GitHub logins whose reviews reach the agent.
	// Anything else on the pull request is ignored, so it cannot inject instructions.
	Reviewers           []string
	Checks              map[string][]string
	CheckTimeoutMinutes int
	// Preflight commands check the environment (e.g. `docker info`) before a
	// run does anything. A failure stops the run without touching any slice,
	// so a stopped daemon never costs agent attempts.
	Preflight      []string
	MaxAttempts    int
	MaxOpenPRs     int
	DraftPRs       bool
	ProtectedPaths []string
	Agent          AgentConfig
}

type AgentConfig struct {
	Binary       string
	Model        string
	AllowedTools []string
	// ToolHints are extra lines for the agent's rules, about the tools of the
	// repository's language (e.g. how to read a dependency's API).
	ToolHints      []string
	MaxBudgetUSD   float64
	TimeoutMinutes int
	// IdleTimeoutMinutes stops the agent when it writes nothing for this long.
	IdleTimeoutMinutes int
}

// DefaultConfig holds the settings that do not depend on the repository's
// language. It defines no checks: a preset (or the config file) adds them.
func DefaultConfig() Config {
	return Config{
		Remote:              "origin",
		BaseBranch:          "main",
		CheckTimeoutMinutes: 15,
		MaxAttempts:         3,
		MaxOpenPRs:          1,
		ProtectedPaths:      []string{".orchestrator/"},
		Agent: AgentConfig{
			Binary:             "claude",
			AllowedTools:       slices.Clone(baseTools),
			MaxBudgetUSD:       10,
			TimeoutMinutes:     60,
			IdleTimeoutMinutes: 15,
		},
	}
}

// baseTools are allowed in every preset: reading and editing files, and
// looking at the working tree.
var baseTools = []string{
	"Read", "Glob", "Grep", "Edit", "Write",
	"Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)",
	"Bash(ls:*)", "Bash(mkdir:*)",
}

// preset is what init adds to DefaultConfig for one language.
type preset struct {
	checks map[string][]string
	tools  []string
	hints  []string
}

var presets = map[string]preset{
	"go": {
		checks: map[string][]string{"go": {"go build ./...", "go vet ./...", "go test ./..."}},
		tools: []string{
			"Bash(go build:*)", "Bash(go test:*)", "Bash(go vet:*)",
			"Bash(go mod tidy:*)", "Bash(go get:*)", "Bash(gofmt:*)",
			"Bash(go version:*)", "Bash(go env:*)", "Bash(go doc:*)",
		},
		hints: []string{"For a dependency's API, run go doc (e.g. go doc github.com/jackc/pgx/v5/pgtype Int8)."},
	},
	"node": {
		checks: map[string][]string{"node": {"npm ci", "npm run build --if-present", "npm test"}},
		tools: []string{
			"Bash(npm ci:*)", "Bash(npm install:*)", "Bash(npm run:*)", "Bash(npm test:*)",
			"Bash(node --version:*)", "Bash(npm --version:*)",
		},
		hints: []string{"For a dependency's API, read its types and README under node_modules/<package>/ with Read and Grep."},
	},
	"python": {
		checks: map[string][]string{"python": {"python -m pytest"}},
		tools: []string{
			"Bash(python -m pytest:*)", "Bash(python -m pydoc:*)", "Bash(python --version:*)",
		},
		hints: []string{"For a dependency's API, run python -m pydoc <module> (e.g. python -m pydoc json.decoder)."},
	},
	"none": {},
}

// PresetNames lists the presets init accepts, sorted.
func PresetNames() []string {
	names := make([]string, 0, len(presets))
	for name := range presets {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// PresetConfig is DefaultConfig plus the checks, tools and hints of one preset.
// "none" adds nothing: its checks have to be written into config.json.
func PresetConfig(name string) (Config, error) {
	p, ok := presets[name]
	if !ok {
		return Config{}, fmt.Errorf("unknown preset %q (one of: %s)", name, strings.Join(PresetNames(), ", "))
	}
	cfg := DefaultConfig()
	cfg.Checks = map[string][]string{}
	for check, cmds := range p.checks {
		cfg.Checks[check] = slices.Clone(cmds)
	}
	cfg.Agent.AllowedTools = append(cfg.Agent.AllowedTools, p.tools...)
	cfg.Agent.ToolHints = slices.Clone(p.hints)
	return cfg, nil
}

// CheckCommands lists the commands of the named checks, in the order of names
// and then of each check's commands, as the check runner runs them.
func (c Config) CheckCommands(names []string) []CheckCommand {
	var cmds []CheckCommand
	for _, name := range names {
		for _, command := range c.Checks[name] {
			cmds = append(cmds, CheckCommand{Check: name, Command: command})
		}
	}
	return cmds
}

// Validate checks a config before a command uses it.
func (c Config) Validate() error { return c.validate(true) }

// ValidateWithoutChecks is Validate without requiring a check. Only init with
// the "none" preset uses it: its checks are written into config.json afterwards.
func (c Config) ValidateWithoutChecks() error { return c.validate(false) }

func (c Config) validate(requireChecks bool) error {
	var errs []error
	if c.GitHubRepo == "" {
		errs = append(errs, errors.New("github_repo is required (owner/name)"))
	}
	if c.SDD != "" && !isLocalPath(c.SDD) {
		errs = append(errs, fmt.Errorf("sdd %q must be a path inside the repository", c.SDD))
	}
	if len(c.Reviewers) == 0 {
		errs = append(errs, errors.New("reviewers is required: only their reviews are sent to the agent"))
	}
	if requireChecks && len(c.Checks) == 0 {
		errs = append(errs, errors.New("checks is required: define at least one in config.json"))
	}
	for name, cmds := range c.Checks {
		if len(cmds) == 0 {
			errs = append(errs, fmt.Errorf("check %q has no commands", name))
		}
		for _, cmd := range cmds {
			if strings.TrimSpace(cmd) == "" {
				errs = append(errs, fmt.Errorf("check %q has an empty command", name))
			}
		}
	}
	if c.MaxAttempts < 1 || c.MaxOpenPRs < 1 || c.CheckTimeoutMinutes < 1 || c.Agent.TimeoutMinutes < 1 || c.Agent.IdleTimeoutMinutes < 1 {
		errs = append(errs, errors.New("max_attempts, max_open_prs, check_timeout_minutes agent.timeout_minutes and agent.idle_timeout_minutes must be at least 1"))
	}
	return errors.Join(errs...)
}
