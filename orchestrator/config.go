// Package orchestrator is the use case: draft a plan from a design document,
// then, one run at a time, implement slices and follow their pull requests.
package orchestrator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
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

// configFile is domain.Config as written in config.json. The field order and
// tags are the file format: changing them changes the bytes init writes.
type configFile struct {
	GitHubRepo          string              `json:"github_repo"`
	Remote              string              `json:"remote"`
	BaseBranch          string              `json:"base_branch"`
	SDD                 string              `json:"sdd,omitempty"`
	Reviewers           []string            `json:"reviewers"`
	Checks              map[string][]string `json:"checks"`
	CheckTimeoutMinutes int                 `json:"check_timeout_minutes"`
	Preflight           []string            `json:"preflight"`
	MaxAttempts         int                 `json:"max_attempts"`
	MaxOpenPRs          int                 `json:"max_open_prs"`
	DraftPRs            bool                `json:"draft_prs"`
	ProtectedPaths      []string            `json:"protected_paths"`
	Agent               agentConfigFile     `json:"agent"`
}

type agentConfigFile struct {
	Binary             string   `json:"binary"`
	Model              string   `json:"model"`
	AllowedTools       []string `json:"allowed_tools"`
	ToolHints          []string `json:"tool_hints,omitempty"`
	MaxBudgetUSD       float64  `json:"max_budget_usd"`
	TimeoutMinutes     int      `json:"timeout_minutes"`
	IdleTimeoutMinutes int      `json:"idle_timeout_minutes"`
}

func toConfigFile(c domain.Config) configFile {
	return configFile{
		GitHubRepo: c.GitHubRepo, Remote: c.Remote, BaseBranch: c.BaseBranch, SDD: c.SDD,
		Reviewers: c.Reviewers, Checks: c.Checks, CheckTimeoutMinutes: c.CheckTimeoutMinutes,
		Preflight: c.Preflight, MaxAttempts: c.MaxAttempts, MaxOpenPRs: c.MaxOpenPRs,
		DraftPRs: c.DraftPRs, ProtectedPaths: c.ProtectedPaths,
		Agent: agentConfigFile{
			Binary: c.Agent.Binary, Model: c.Agent.Model, AllowedTools: c.Agent.AllowedTools,
			ToolHints: c.Agent.ToolHints, MaxBudgetUSD: c.Agent.MaxBudgetUSD,
			TimeoutMinutes: c.Agent.TimeoutMinutes, IdleTimeoutMinutes: c.Agent.IdleTimeoutMinutes,
		},
	}
}

func (f configFile) domain() domain.Config {
	return domain.Config{
		GitHubRepo: f.GitHubRepo, Remote: f.Remote, BaseBranch: f.BaseBranch, SDD: f.SDD,
		Reviewers: f.Reviewers, Checks: f.Checks, CheckTimeoutMinutes: f.CheckTimeoutMinutes,
		Preflight: f.Preflight, MaxAttempts: f.MaxAttempts, MaxOpenPRs: f.MaxOpenPRs,
		DraftPRs: f.DraftPRs, ProtectedPaths: f.ProtectedPaths,
		Agent: domain.AgentConfig{
			Binary: f.Agent.Binary, Model: f.Agent.Model, AllowedTools: f.Agent.AllowedTools,
			ToolHints: f.Agent.ToolHints, MaxBudgetUSD: f.Agent.MaxBudgetUSD,
			TimeoutMinutes: f.Agent.TimeoutMinutes, IdleTimeoutMinutes: f.Agent.IdleTimeoutMinutes,
		},
	}
}

// LoadConfig reads config.json over the defaults: a field the file leaves out
// keeps its default, and a field the file does not know is an error.
func LoadConfig(path string) (domain.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.Config{}, fmt.Errorf("read config (run `orchestrator init` first?): %w", err)
	}
	file := toConfigFile(domain.DefaultConfig())
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return domain.Config{}, fmt.Errorf("decode %s: %w", path, err)
	}
	cfg := file.domain()
	return cfg, cfg.Validate()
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
