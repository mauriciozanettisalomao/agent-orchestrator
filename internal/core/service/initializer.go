package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
)

var _ in.Initializer = (*Initializer)(nil)

// Initializer writes config.json from a preset, and the .gitignore entries.
//
// Example: init -github acme/my-service -reviewers alice -preset go
//
//	no config yet                → the go preset's checks and tools, github_repo acme/my-service,
//	                               reviewers [alice]; validated, then ConfigStorer.Create writes
//	                               config.json and the .gitignore entries
//	config.json already there    → "<path> already exists", nothing written (checked first)
//	no -preset                   → "a preset is required (one of: go, node, none, python)"
//	-preset none                 → validated without checks: the human adds them before `run`
//
// Ports: ConfigStorer.
type Initializer struct {
	ports
}

// Init refuses to overwrite an existing config.
func (s *Initializer) Init(_ context.Context, opts in.InitOptions) error {
	if s.configs.Exists() {
		return fmt.Errorf("%s already exists", s.configs.Path())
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
	return s.configs.Create(cfg)
}

// NewInitializer needs WithConfigStorer.
func NewInitializer(opts ...Option) *Initializer {
	return &Initializer{ports: newPorts(opts)}
}
