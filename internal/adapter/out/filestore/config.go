package filestore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

var _ out.ConfigStorer = (*ConfigStore)(nil)

// ConfigStore reads and creates .orchestrator/config.json.
type ConfigStore struct {
	ws workspace
}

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

// Load reads config.json over the defaults: a field the file leaves out
// keeps its default, and a field the file does not know is an error.
func (s *ConfigStore) Load() (domain.Config, error) {
	path := s.ws.configPath()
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

// Create writes config.json (creating .orchestrator/specs/ on the way) and
// appends the missing machine-local entries to .gitignore. It refuses to
// overwrite an existing config. It does not validate cfg: the caller does.
func (s *ConfigStore) Create(cfg domain.Config) error {
	if s.Exists() {
		return fmt.Errorf("%s already exists", s.ws.configPath())
	}
	if err := os.MkdirAll(s.ws.specsDir(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(toConfigFile(cfg), "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.ws.configPath(), append(data, '\n'), 0o644); err != nil {
		return err
	}
	return ensureGitignore(s.ws.gitignorePath())
}

func (s *ConfigStore) Exists() bool {
	_, err := os.Stat(s.ws.configPath())
	return err == nil
}

func (s *ConfigStore) Path() string { return s.ws.configPath() }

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

// NewConfigStore returns the config store of the repository at root.
func NewConfigStore(root string) *ConfigStore {
	return &ConfigStore{ws: workspace{root: root}}
}
