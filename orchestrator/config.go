// Package orchestrator is the use case: draft a plan from a design document,
// then, one run at a time, implement slices and follow their pull requests.
package orchestrator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Workspace locates the orchestrator's files inside the target repository.
type Workspace struct {
	Root string
}

const orchestratorDir = ".orchestrator"

func (w Workspace) path(parts ...string) string {
	return filepath.Join(append([]string{w.Root, orchestratorDir}, parts...)...)
}

func (w Workspace) ConfigPath() string            { return w.path("config.json") }
func (w Workspace) PlanPath() string              { return w.path("plan.json") }
func (w Workspace) StatePath() string             { return w.path("state.json") }
func (w Workspace) LockPath() string              { return w.path("run.lock") }
func (w Workspace) SplitNotesPath() string        { return w.path("split-notes.md") }
func (w Workspace) SpecsDir() string              { return w.path("specs") }
func (w Workspace) LogsDir() string               { return w.path("logs") }
func (w Workspace) WorktreePath(id string) string { return w.path("worktrees", id) }

// gitignored lists the machine-local files; plan, specs and config are committed.
var gitignored = []string{
	".orchestrator/state.json",
	".orchestrator/run.lock",
	".orchestrator/worktrees/",
	".orchestrator/logs/",
}

type Config struct {
	GitHubRepo string `json:"github_repo"` // owner/name
	Remote     string `json:"remote"`
	BaseBranch string `json:"base_branch"`
	// SDD is the design document, relative to the repository root. Only split
	// needs it; without it, plan.json and the specs are written by hand.
	SDD string `json:"sdd,omitempty"`
	// Reviewers are the only GitHub logins whose reviews reach the agent.
	// Anything else on the pull request is ignored, so it cannot inject instructions.
	Reviewers           []string            `json:"reviewers"`
	Checks              map[string][]string `json:"checks"`
	CheckTimeoutMinutes int                 `json:"check_timeout_minutes"`
	// Preflight commands check the environment (e.g. `docker info`) before a
	// run does anything. A failure stops the run without touching any slice,
	// so a stopped daemon never costs agent attempts.
	Preflight      []string    `json:"preflight"`
	MaxAttempts    int         `json:"max_attempts"`
	MaxOpenPRs     int         `json:"max_open_prs"`
	DraftPRs       bool        `json:"draft_prs"`
	ProtectedPaths []string    `json:"protected_paths"`
	Agent          AgentConfig `json:"agent"`
}

type AgentConfig struct {
	Binary       string   `json:"binary"`
	Model        string   `json:"model"`
	AllowedTools []string `json:"allowed_tools"`
	// ToolHints are extra lines for the agent's rules, about the tools of the
	// repository's language (e.g. how to read a dependency's API).
	ToolHints      []string `json:"tool_hints,omitempty"`
	MaxBudgetUSD   float64  `json:"max_budget_usd"`
	TimeoutMinutes int      `json:"timeout_minutes"`
	// IdleTimeoutMinutes stops the agent when it writes nothing for this long.
	IdleTimeoutMinutes int `json:"idle_timeout_minutes"`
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

func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config (run `orchestrator init` first?): %w", err)
	}
	cfg := DefaultConfig()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode %s: %w", path, err)
	}
	return cfg, cfg.Validate()
}

func (c Config) Validate() error { return c.validate(true) }

// validate checks the config; requireChecks is false only for init with the
// "none" preset, whose checks are written into config.json afterwards.
func (c Config) validate(requireChecks bool) error {
	var errs []error
	if c.GitHubRepo == "" {
		errs = append(errs, errors.New("github_repo is required (owner/name)"))
	}
	if c.SDD != "" && !filepath.IsLocal(c.SDD) {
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

// secretEnv never reaches the agent or the checks: the agent has no business
// with GitHub, and code it writes runs during the checks. That includes the
// SSH agent socket, which would let that code push with your key.
var secretEnv = map[string]bool{
	"ORCHESTRATOR_GITHUB_TOKEN": true,
	"GITHUB_TOKEN":              true,
	"GH_TOKEN":                  true,
	"GITHUB_PAT":                true,
	"SSH_AUTH_SOCK":             true,
	"SSH_AGENT_PID":             true,
}

func agentEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if !secretEnv[key] {
			env = append(env, kv)
		}
	}
	return env
}
