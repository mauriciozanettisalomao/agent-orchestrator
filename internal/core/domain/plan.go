package domain

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

// SpecsDir is where every spec file must live, relative to the repository root.
const SpecsDir = ".orchestrator/specs/"

// Plan is the ordered list of slices. Order matters: a slice may only depend
// on slices listed before it, which rules out cycles by construction.
type Plan struct {
	Tasks []Spec
}

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Validate reports every problem at once, so a human can fix the plan in one
// pass. It returns nil or an *apperrors.InvalidPlanError.
func (p Plan) Validate(checks map[string][]string) error {
	if len(p.Tasks) == 0 {
		return &apperrors.InvalidPlanError{Problems: []error{errors.New("plan has no tasks")}}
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
		if !isLocalPath(t.SpecFile) || !strings.HasPrefix(path.Clean(t.SpecFile), SpecsDir) {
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
	if len(errs) == 0 {
		return nil
	}
	return &apperrors.InvalidPlanError{Problems: errs}
}

// isLocalPath is filepath.IsLocal for the slash-separated paths of a Unix
// repository (the orchestrator relies on flock, so it runs on Unix only):
// not empty, not absolute, and not escaping its root once cleaned. The domain
// does not import path/filepath, which is about the host's file system.
func isLocalPath(p string) bool {
	if p == "" || path.IsAbs(p) {
		return false
	}
	clean := path.Clean(p)
	return clean != ".." && !strings.HasPrefix(clean, "../")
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
