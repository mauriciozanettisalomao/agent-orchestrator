package filestore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

var _ out.PlanReader = (*PlanStore)(nil)

// PlanStore reads .orchestrator/plan.json.
type PlanStore struct {
	ws workspace
}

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

// Read decodes plan.json, refusing unknown fields. It does not validate the
// plan: callers do, with the config's checks.
func (s *PlanStore) Read() (domain.Plan, error) {
	path := s.ws.planPath()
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

func (s *PlanStore) Exists() bool {
	_, err := os.Stat(s.ws.planPath())
	return err == nil
}

func (s *PlanStore) Path() string { return s.ws.planPath() }

func (s *PlanStore) CreateSpecsDir() error {
	return os.MkdirAll(s.ws.specsDir(), 0o755)
}

// NewPlanStore returns the plan store of the repository at root.
func NewPlanStore(root string) *PlanStore {
	return &PlanStore{ws: workspace{root: root}}
}
