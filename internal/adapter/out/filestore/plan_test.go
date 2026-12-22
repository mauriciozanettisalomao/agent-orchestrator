package filestore

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

func writePlan(t *testing.T, root, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".orchestrator"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orchestrator", "plan.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadPlan(t *testing.T) {
	root := t.TempDir()
	writePlan(t, root, `{"tasks": [
  {"id": "0.1", "title": "Domain", "spec": ".orchestrator/specs/0.1.md", "depends_on": [], "checks": ["go"]},
  {"id": "0.2", "title": "Adapters", "spec": ".orchestrator/specs/0.2.md", "depends_on": ["0.1"], "checks": ["go"]}
]}`)
	store := NewPlanStore(root)
	if !store.Exists() {
		t.Fatal("Exists = false for a plan on disk")
	}
	plan, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Plan{Tasks: []domain.Spec{
		{ID: "0.1", Title: "Domain", SpecFile: ".orchestrator/specs/0.1.md", DependsOn: []string{}, Checks: []string{"go"}},
		{ID: "0.2", Title: "Adapters", SpecFile: ".orchestrator/specs/0.2.md", DependsOn: []string{"0.1"}, Checks: []string{"go"}},
	}}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan = %+v, want %+v", plan, want)
	}
}

func TestLoadPlanRejectsUnknownFields(t *testing.T) {
	root := t.TempDir()
	writePlan(t, root, `{"tasks": [{"id": "0.1", "title": "Domain", "spec": ".orchestrator/specs/0.1.md", "checks": ["go"], "priority": 1}]}`)
	store := NewPlanStore(root)
	if _, err := store.Read(); err == nil || !strings.Contains(err.Error(), "priority") || !strings.HasPrefix(err.Error(), "decode "+store.Path()) {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanMissing(t *testing.T) {
	root := t.TempDir()
	store := NewPlanStore(root)
	if store.Exists() {
		t.Fatal("Exists = true without a plan")
	}
	if want := filepath.Join(root, ".orchestrator", "plan.json"); store.Path() != want {
		t.Fatalf("Path = %q, want %q", store.Path(), want)
	}
	if err := store.CreateSpecsDir(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, ".orchestrator", "specs")); err != nil || !info.IsDir() {
		t.Fatalf("specs dir: %v", err)
	}
}
