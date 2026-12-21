package orchestrator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

// planFile is domain.Plan as written in plan.json.
type planFile struct {
	Tasks []specJSON `json:"tasks"`
}

type specJSON struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	SpecFile  string   `json:"spec"`
	DependsOn []string `json:"depends_on"`
	Checks    []string `json:"checks"`
}

// loadPlan decodes plan.json, refusing unknown fields. It does not validate
// the plan: callers do, with the config's checks.
func loadPlan(path string) (domain.Plan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.Plan{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f planFile
	if err := dec.Decode(&f); err != nil {
		return domain.Plan{}, fmt.Errorf("decode %s: %w", path, err)
	}
	var p domain.Plan
	for _, s := range f.Tasks {
		p.Tasks = append(p.Tasks, domain.Spec{ID: s.ID, Title: s.Title, SpecFile: s.SpecFile, DependsOn: s.DependsOn, Checks: s.Checks})
	}
	return p, nil
}
