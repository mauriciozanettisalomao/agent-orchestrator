// Package in declares the driving ports: one interface per use case. The CLI
// (and later the web UI) calls the core only through them.
package in

import "context"

// InitOptions is what init needs to write config.json.
type InitOptions struct {
	GitHubRepo string
	SDD        string // optional: only split needs it
	Reviewers  []string
	Preset     string // a name from domain.PresetNames
}

// SplitResult is what split reports once the drafted plan is valid.
type SplitResult struct {
	Reply      string  // the planner's final reply: the slices and what it found ambiguous
	Slices     int     // how many slices the drafted plan has
	CostUSD    float64 // what the planner cost
	BaseBranch string  // where the human pushes the plan before `run`
}

// Initializer writes config.json from a preset, and the .gitignore entries.
type Initializer interface {
	// Init refuses to overwrite an existing config.
	Init(ctx context.Context, opts InitOptions) error
}

// Splitter drafts the plan and the specs from the design document.
type Splitter interface {
	// Split refuses to replace an existing plan unless force is set.
	Split(ctx context.Context, force bool) (SplitResult, error)
}

// Runner does one unit of work per call: reconcile pull requests, then resume,
// revise or implement one slice.
type Runner interface {
	// Run returns after that one unit of work, or when there is nothing to do.
	Run(ctx context.Context) error
}

// Retrier resumes a slice stopped in needs_human.
type Retrier interface {
	// Retry fails with an *apperrors.InvalidTransitionError on any other status.
	Retry(ctx context.Context, id string) error
}

// Resetter starts a slice over from the base branch.
type Resetter interface {
	// Reset drops the slice's worktree, local branch and pull request; it
	// fails with an *apperrors.InvalidTransitionError unless the slice is
	// needs_human or pr_open.
	Reset(ctx context.Context, id string) error
}
