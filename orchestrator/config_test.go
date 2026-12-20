package orchestrator

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPresetConfig(t *testing.T) {
	for _, name := range []string{"go", "node", "python"} {
		cfg, err := PresetConfig(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(cfg.Checks[name]) == 0 {
			t.Errorf("%s: no %q check: %v", name, name, cfg.Checks)
		}
		if len(cfg.Agent.ToolHints) == 0 {
			t.Errorf("%s: no tool hints", name)
		}
		for _, tool := range baseTools {
			if !slices.Contains(cfg.Agent.AllowedTools, tool) {
				t.Errorf("%s: base tool %q missing", name, tool)
			}
		}
	}

	none, err := PresetConfig("none")
	if err != nil {
		t.Fatal(err)
	}
	if len(none.Checks) != 0 || len(none.Agent.ToolHints) != 0 || !slices.Equal(none.Agent.AllowedTools, baseTools) {
		t.Errorf("none adds something: %+v", none)
	}

	if _, err := PresetConfig("rust"); err == nil || !strings.Contains(err.Error(), "go, node, none, python") {
		t.Errorf("unknown preset: err = %v", err)
	}
}

func TestPresetConfigDoesNotShareState(t *testing.T) {
	a, _ := PresetConfig("go")
	a.Checks["go"][0] = "changed"
	a.Agent.AllowedTools[0] = "changed"
	b, _ := PresetConfig("go")
	if b.Checks["go"][0] == "changed" || b.Agent.AllowedTools[0] == "changed" {
		t.Fatal("a preset's config shares slices with the next one")
	}
}

func TestValidateSDDOptional(t *testing.T) {
	cfg, _ := PresetConfig("go")
	cfg.GitHubRepo = "owner/name"
	cfg.Reviewers = []string{"someone"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("no sdd: %v", err)
	}
	cfg.SDD = "../outside.md"
	if err := cfg.Validate(); err == nil {
		t.Fatal("sdd outside the repository was accepted")
	}
}

func TestInit(t *testing.T) {
	opts := InitOptions{GitHubRepo: "owner/name", Reviewers: []string{"someone"}}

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
}
