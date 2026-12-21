package orchestrator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
)

// Init's own rules; the bytes it writes are tested in filestore.
func TestInit(t *testing.T) {
	opts := in.InitOptions{GitHubRepo: "owner/name", Reviewers: []string{"someone"}}

	if err := Init(t.TempDir(), opts); err == nil || !strings.Contains(err.Error(), "preset is required") {
		t.Fatalf("no preset: err = %v", err)
	}

	root := t.TempDir()
	opts.Preset = "none"
	if err := Init(root, opts); err != nil {
		t.Fatalf("none: %v", err)
	}
	config := filepath.Join(root, ".orchestrator", "config.json")
	if _, err := os.Stat(config); err != nil {
		t.Fatal(err)
	}

	// An existing config wins over every other problem, as before.
	opts.Preset = ""
	if err := Init(root, opts); err == nil || err.Error() != config+" already exists" {
		t.Fatalf("existing config: err = %v", err)
	}

	opts.Preset = "go"
	opts.SDD = "../outside.md"
	if err := Init(t.TempDir(), opts); err == nil || !strings.Contains(err.Error(), "must be a path inside the repository") {
		t.Fatalf("bad sdd: err = %v", err)
	}
}
