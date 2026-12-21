package orchestrator

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

func TestLoadPlan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	data := `{"tasks": [
  {"id": "0.1", "title": "Domain", "spec": ".orchestrator/specs/0.1.md", "depends_on": [], "checks": ["go"]},
  {"id": "0.2", "title": "Adapters", "spec": ".orchestrator/specs/0.2.md", "depends_on": ["0.1"], "checks": ["go"]}
]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := loadPlan(path)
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
	path := filepath.Join(t.TempDir(), "plan.json")
	data := `{"tasks": [{"id": "0.1", "title": "Domain", "spec": ".orchestrator/specs/0.1.md", "checks": ["go"], "priority": 1}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPlan(path); err == nil || !strings.Contains(err.Error(), "priority") || !strings.HasPrefix(err.Error(), "decode "+path) {
		t.Fatalf("err = %v", err)
	}
}
