package service

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
)

// Init's own rules; the bytes the config store writes are tested in filestore.
func TestInitializer(t *testing.T) {
	ctx := context.Background()
	opts := in.InitOptions{GitHubRepo: "acme/my-service", Reviewers: []string{"alice"}, Preset: "go", SDD: "docs/design.md"}

	t.Run("creates the config from the preset", func(t *testing.T) {
		configs := &fakeConfigs{}
		if err := NewInitializer(WithConfigStorer(configs)).Init(ctx, opts); err != nil {
			t.Fatal(err)
		}
		if len(configs.created) != 1 {
			t.Fatalf("created %d configs, want 1", len(configs.created))
		}
		cfg := configs.created[0]
		if cfg.GitHubRepo != "acme/my-service" || cfg.SDD != "docs/design.md" || !slices.Equal(cfg.Reviewers, []string{"alice"}) {
			t.Fatalf("config = %+v", cfg)
		}
		if _, ok := cfg.Checks["go"]; !ok {
			t.Fatalf("the go preset's check is missing: %v", cfg.Checks)
		}
	})

	t.Run("none needs no checks", func(t *testing.T) {
		configs := &fakeConfigs{}
		none := opts
		none.Preset = "none"
		if err := NewInitializer(WithConfigStorer(configs)).Init(ctx, none); err != nil {
			t.Fatal(err)
		}
		if len(configs.created) != 1 || len(configs.created[0].Checks) != 0 {
			t.Fatalf("created = %+v", configs.created)
		}
	})

	t.Run("refuses an existing config before anything else", func(t *testing.T) {
		configs := &fakeConfigs{exists: true}
		noPreset := opts
		noPreset.Preset = ""
		err := NewInitializer(WithConfigStorer(configs)).Init(ctx, noPreset)
		if want := "/repo/.orchestrator/config.json already exists"; err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if len(configs.created) != 0 {
			t.Fatal("an existing config was overwritten")
		}
	})

	t.Run("refuses a missing preset", func(t *testing.T) {
		configs := &fakeConfigs{}
		noPreset := opts
		noPreset.Preset = ""
		err := NewInitializer(WithConfigStorer(configs)).Init(ctx, noPreset)
		if want := "a preset is required (one of: go, node, none, python)"; err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if len(configs.created) != 0 {
			t.Fatal("created a config without a preset")
		}
	})

	t.Run("refuses an unknown preset", func(t *testing.T) {
		unknown := opts
		unknown.Preset = "rust"
		err := NewInitializer(WithConfigStorer(&fakeConfigs{})).Init(ctx, unknown)
		if want := `unknown preset "rust" (one of: go, node, none, python)`; err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})

	t.Run("refuses an invalid config", func(t *testing.T) {
		configs := &fakeConfigs{}
		outside := opts
		outside.SDD = "../outside.md"
		err := NewInitializer(WithConfigStorer(configs)).Init(ctx, outside)
		if err == nil || !strings.Contains(err.Error(), "must be a path inside the repository") {
			t.Fatalf("err = %v", err)
		}
		if len(configs.created) != 0 {
			t.Fatal("created an invalid config")
		}
	})
}
