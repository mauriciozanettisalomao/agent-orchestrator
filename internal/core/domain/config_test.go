package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestCheckCommands(t *testing.T) {
	c := Config{Checks: map[string][]string{"go": {"go vet ./...", "go test ./..."}, "lint": {"golangci-lint run"}}}
	got := c.CheckCommands([]string{"lint", "go"})
	want := []CheckCommand{
		{Check: "lint", Command: "golangci-lint run"},
		{Check: "go", Command: "go vet ./..."},
		{Check: "go", Command: "go test ./..."},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("CheckCommands = %v, want %v", got, want)
	}
}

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
	cfg.SDD = "/etc/design.md"
	if err := cfg.Validate(); err == nil {
		t.Fatal("absolute sdd was accepted")
	}
}

func TestValidateWithoutChecks(t *testing.T) {
	cfg, _ := PresetConfig("none")
	cfg.GitHubRepo = "owner/name"
	cfg.Reviewers = []string{"someone"}
	if err := cfg.ValidateWithoutChecks(); err != nil {
		t.Fatalf("without checks: %v", err)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "checks is required") {
		t.Fatalf("Validate: err = %v", err)
	}
}
