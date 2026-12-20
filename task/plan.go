package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// SpecsDir is where every spec file must live, relative to the repository root.
const SpecsDir = ".orchestrator/specs/"

// Plan is the ordered list of slices. Order matters: a slice may only depend
// on slices listed before it, which rules out cycles by construction.
type Plan struct {
	Tasks []Spec `json:"tasks"`
}

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func LoadPlan(path string) (Plan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Plan{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p Plan
	if err := dec.Decode(&p); err != nil {
		return Plan{}, fmt.Errorf("decode %s: %w", path, err)
	}
	return p, nil
}

// Validate reports every problem at once, so a human can fix the plan in one pass.
func (p Plan) Validate(checks map[string][]string) error {
	if len(p.Tasks) == 0 {
		return errors.New("plan has no tasks")
	}
	var errs []error
	seen := map[string]bool{}
	for _, t := range p.Tasks {
		if !validID.MatchString(t.ID) || strings.Contains(t.ID, "..") || strings.HasSuffix(t.ID, ".lock") {
			errs = append(errs, fmt.Errorf("task %q: id must match %s and not contain '..'", t.ID, validID))
		}
		if seen[t.ID] {
			errs = append(errs, fmt.Errorf("task %q: listed twice", t.ID))
		}
		if strings.TrimSpace(t.Title) == "" {
			errs = append(errs, fmt.Errorf("task %q: missing title", t.ID))
		}
		clean := filepath.ToSlash(filepath.Clean(t.SpecFile))
		if !filepath.IsLocal(t.SpecFile) || !strings.HasPrefix(clean, SpecsDir) {
			errs = append(errs, fmt.Errorf("task %q: spec %q must be a file under %s", t.ID, t.SpecFile, SpecsDir))
		}
		for _, dep := range t.DependsOn {
			if !seen[dep] {
				errs = append(errs, fmt.Errorf("task %q: depends on %q, which is not listed before it", t.ID, dep))
			}
		}
		if len(t.Checks) == 0 {
			errs = append(errs, fmt.Errorf("task %q: names no checks", t.ID))
		}
		for _, c := range t.Checks {
			if _, ok := checks[c]; !ok {
				errs = append(errs, fmt.Errorf("task %q: check %q is not defined in config.json", t.ID, c))
			}
		}
		seen[t.ID] = true
	}
	return errors.Join(errs...)
}

// Next returns the first pending slice whose dependencies are all merged.
func (p Plan) Next(states map[string]*State) (Spec, bool) {
	for _, t := range p.Tasks {
		if st := states[t.ID]; st != nil && st.Status != StatusPending {
			continue
		}
		if len(p.WaitingOn(t, states)) == 0 {
			return t, true
		}
	}
	return Spec{}, false
}

// WaitingOn lists the dependencies of t that are not merged yet.
func (p Plan) WaitingOn(t Spec, states map[string]*State) []string {
	var waiting []string
	for _, dep := range t.DependsOn {
		if st := states[dep]; st == nil || st.Status != StatusMerged {
			waiting = append(waiting, dep)
		}
	}
	return waiting
}
