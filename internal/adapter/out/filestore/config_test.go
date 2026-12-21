package filestore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

func writeConfig(t *testing.T, root, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".orchestrator"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orchestrator", "config.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func presetConfig(t *testing.T, preset string) domain.Config {
	t.Helper()
	cfg, err := domain.PresetConfig(preset)
	if err != nil {
		t.Fatal(err)
	}
	cfg.GitHubRepo = "owner/name"
	cfg.Reviewers = []string{"someone"}
	return cfg
}

// TestInit is init's file side: a "none" config is written but does not load
// until checks are added; a preset config loads back.
func TestInit(t *testing.T) {
	root := t.TempDir()
	store := NewConfigStore(root)
	if err := store.Create(presetConfig(t, "none")); err != nil {
		t.Fatalf("none: %v", err)
	}
	if _, err := store.Load(); err == nil || !strings.Contains(err.Error(), "checks is required") {
		t.Fatalf("loading a config without checks: err = %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, ".orchestrator", "specs")); err != nil || !info.IsDir() {
		t.Fatalf("specs dir: %v", err)
	}

	root = t.TempDir()
	store = NewConfigStore(root)
	if err := store.Create(presetConfig(t, "python")); err != nil {
		t.Fatalf("python: %v", err)
	}
	cfg, err := store.Load()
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

func TestCreateWritesTheSameBytes(t *testing.T) {
	root := t.TempDir()
	store := NewConfigStore(root)
	cfg := presetConfig(t, "go")
	cfg.SDD = "docs/design.md"
	if err := store.Create(cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != goConfigFixture {
		t.Fatalf("config.json differs from the fixture:\n%s", data)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SDD != "docs/design.md" || len(loaded.Agent.AllowedTools) != 19 || loaded.MaxAttempts != 3 {
		t.Fatalf("loaded config = %+v", loaded)
	}
}

func TestCreateRefusesAnExistingConfig(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, "{}")
	store := NewConfigStore(root)
	if !store.Exists() {
		t.Fatal("Exists = false for a config on disk")
	}
	err := store.Create(presetConfig(t, "go"))
	if want := store.Path() + " already exists"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if data, _ := os.ReadFile(store.Path()); string(data) != "{}" {
		t.Fatalf("config overwritten: %s", data)
	}
	if NewConfigStore(t.TempDir()).Exists() {
		t.Fatal("Exists = true without a config")
	}
}

func TestCreateAppendsOnlyMissingGitignoreLines(t *testing.T) {
	root := t.TempDir()
	gitignore := filepath.Join(root, ".gitignore")
	// No trailing newline, and two of the four entries already there.
	if err := os.WriteFile(gitignore, []byte("bin/\n.orchestrator/run.lock\n.orchestrator/logs/"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := NewConfigStore(root).Create(presetConfig(t, "go")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(gitignore)
	if err != nil {
		t.Fatal(err)
	}
	want := "bin/\n.orchestrator/run.lock\n.orchestrator/logs/\n# agent-orchestrator\n.orchestrator/state.json\n.orchestrator/worktrees/\n"
	if string(data) != want {
		t.Fatalf(".gitignore = %q, want %q", data, want)
	}

	// Everything present: the file is left alone.
	if err := ensureGitignore(gitignore); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(gitignore); string(again) != want {
		t.Fatalf("second pass changed .gitignore: %q", again)
	}

	// No .gitignore yet.
	root = t.TempDir()
	if err := NewConfigStore(root).Create(presetConfig(t, "go")); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(root, ".gitignore"))
	if want := "# agent-orchestrator\n.orchestrator/state.json\n.orchestrator/run.lock\n.orchestrator/worktrees/\n.orchestrator/logs/\n"; string(data) != want {
		t.Fatalf("new .gitignore = %q, want %q", data, want)
	}
}

// A config file's checks replace the defaults instead of being merged with them.
func TestLoadConfigChecksAreOnlyTheFiles(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `{"github_repo": "owner/name", "reviewers": ["someone"], "checks": {"node": ["npm test"]}}`)
	cfg, err := NewConfigStore(root).Load()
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
	root := t.TempDir()
	writeConfig(t, root, `{"github_repo": "owner/name", "reviewers": ["someone"], "checks": {"go": ["go test ./..."]}, "agent": {"binray": "x"}}`)
	store := NewConfigStore(root)
	_, err := store.Load()
	if err == nil || !strings.Contains(err.Error(), "binray") || !strings.HasPrefix(err.Error(), "decode "+store.Path()) {
		t.Fatalf("err = %v", err)
	}
	writeConfig(t, root, `{"github_repo": "owner/name", "reviewers": ["someone"], "checks": {"go": ["go test ./..."]}, "colour": "red"}`)
	if _, err := store.Load(); err == nil || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("top-level unknown field: err = %v", err)
	}
}

func TestLoadConfigMissing(t *testing.T) {
	_, err := NewConfigStore(t.TempDir()).Load()
	if err == nil || !strings.HasPrefix(err.Error(), "read config (run `orchestrator init` first?): ") {
		t.Fatalf("err = %v", err)
	}
}
