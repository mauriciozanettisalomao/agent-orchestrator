package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
)

func TestInit(t *testing.T) {
	opts := in.InitOptions{GitHubRepo: "owner/name", Reviewers: []string{"someone"}}

	if err := Init(t.TempDir(), opts); err == nil || !strings.Contains(err.Error(), "preset is required") {
		t.Fatalf("no preset: err = %v", err)
	}

	// "none" writes a config without checks; run refuses it until checks are added.
	root := t.TempDir()
	opts.Preset = "none"
	if err := Init(root, opts); err != nil {
		t.Fatalf("none: %v", err)
	}
	if _, err := LoadConfig(Workspace{Root: root}.ConfigPath()); err == nil || !strings.Contains(err.Error(), "checks is required") {
		t.Fatalf("loading a config without checks: err = %v", err)
	}

	root = t.TempDir()
	opts.Preset = "python"
	if err := Init(root, opts); err != nil {
		t.Fatalf("python: %v", err)
	}
	cfg, err := LoadConfig(Workspace{Root: root}.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Checks["python"]; !ok || cfg.SDD != "" {
		t.Fatalf("python config: checks %v, sdd %q", cfg.Checks, cfg.SDD)
	}
}

// goConfigFixture is config.json as init wrote it before the domain types,
// for the go preset.
const goConfigFixture = `{
  "github_repo": "owner/name",
  "remote": "origin",
  "base_branch": "main",
  "sdd": "docs/design.md",
  "reviewers": [
    "someone"
  ],
  "checks": {
    "go": [
      "go build ./...",
      "go vet ./...",
      "go test ./..."
    ]
  },
  "check_timeout_minutes": 15,
  "preflight": null,
  "max_attempts": 3,
  "max_open_prs": 1,
  "draft_prs": false,
  "protected_paths": [
    ".orchestrator/"
  ],
  "agent": {
    "binary": "claude",
    "model": "",
    "allowed_tools": [
      "Read",
      "Glob",
      "Grep",
      "Edit",
      "Write",
      "Bash(git status:*)",
      "Bash(git diff:*)",
      "Bash(git log:*)",
      "Bash(ls:*)",
      "Bash(mkdir:*)",
      "Bash(go build:*)",
      "Bash(go test:*)",
      "Bash(go vet:*)",
      "Bash(go mod tidy:*)",
      "Bash(go get:*)",
      "Bash(gofmt:*)",
      "Bash(go version:*)",
      "Bash(go env:*)",
      "Bash(go doc:*)"
    ],
    "tool_hints": [
      "For a dependency's API, run go doc (e.g. go doc github.com/jackc/pgx/v5/pgtype Int8)."
    ],
    "max_budget_usd": 10,
    "timeout_minutes": 60,
    "idle_timeout_minutes": 15
  }
}
`

func TestInitWritesTheSameBytes(t *testing.T) {
	root := t.TempDir()
	opts := in.InitOptions{GitHubRepo: "owner/name", SDD: "docs/design.md", Reviewers: []string{"someone"}, Preset: "go"}
	if err := Init(root, opts); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(Workspace{Root: root}.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != goConfigFixture {
		t.Fatalf("config.json differs from the fixture:\n%s", data)
	}
	cfg, err := LoadConfig(Workspace{Root: root}.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SDD != "docs/design.md" || len(cfg.Agent.AllowedTools) != 19 || cfg.MaxAttempts != 3 {
		t.Fatalf("loaded config = %+v", cfg)
	}
}

// A config file's checks replace the defaults instead of being merged with them.
func TestLoadConfigChecksAreOnlyTheFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"github_repo": "owner/name", "reviewers": ["someone"], "checks": {"node": ["npm test"]}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 1 || cfg.Checks["node"] == nil {
		t.Fatalf("checks = %v", cfg.Checks)
	}
	if cfg.Remote != "origin" || cfg.Agent.Binary != "claude" {
		t.Fatalf("defaults lost: %+v", cfg)
	}
}

func TestLoadConfigRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"github_repo": "owner/name", "reviewers": ["someone"], "checks": {"go": ["go test ./..."]}, "agent": {"binray": "x"}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "binray") {
		t.Fatalf("err = %v", err)
	}
}
