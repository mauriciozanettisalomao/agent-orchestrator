// Package out declares the driven ports: what the core needs from the outside
// (files, git, GitHub, the coding agent, the check commands). Adapters
// implement them; the core never imports an adapter.
package out

import (
	"context"
	"io"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

// ConfigStorer reads and creates the human-owned config.
type ConfigStorer interface {
	// Load reads the config, fills the defaults and validates it.
	Load() (domain.Config, error)
	// Create writes a new config and the .gitignore entries; it refuses to
	// overwrite an existing config.
	Create(cfg domain.Config) error
	// Exists reports whether a config file is there, valid or not.
	Exists() bool
	// Path is where the config lives, for the messages that name it.
	Path() string
}

// PlanReader reads the plan a human reviewed.
type PlanReader interface {
	// Read decodes the plan; it does not validate it.
	Read() (domain.Plan, error)
	// Exists reports whether a plan file is there, valid or not.
	Exists() bool
	// Path is where the plan lives, for the messages that name it.
	Path() string
	// CreateSpecsDir makes the directory split's planner writes the specs into.
	CreateSpecsDir() error
}

// StateStorer persists the orchestrator's progress on every slice.
type StateStorer interface {
	// Load returns an empty map when nothing was saved yet.
	Load() (map[string]*domain.State, error)
	// Save writes every state atomically: a crash never leaves half a file.
	Save(states map[string]*domain.State) error
}

// Locker serializes the commands that change state.
type Locker interface {
	// Lock takes the run lock without waiting, recording command and args as
	// its holder. It fails with an *apperrors.LockHeldError when another
	// command holds it. unlock releases it.
	Lock(command string, args []string) (unlock func(), err error)
}

// DocumentReader reads the markdown files the core needs, and only those.
type DocumentReader interface {
	// SDD reads the design document named in the config.
	SDD() (domain.Document, error)
	// SplitNotes reads the owner's guidance for split; an empty Document, and
	// no error, when there is none.
	SplitNotes() (domain.Document, error)
	// Spec reads a spec file (a path from the plan) from the checkout in dir,
	// that is, as committed on the branch checked out there. dir is the
	// repository root or a slice's worktree (Worktreer.Path).
	Spec(dir, path string) (domain.Document, error)
	// StatSpec checks that a spec file (a path from the plan) exists in the
	// repository root, without reading it; the error says why not.
	StatSpec(path string) error
}

// LogStorer keeps the per-attempt logs (agent transcripts, check output).
type LogStorer interface {
	// Create opens a new log file with that name (a base name) for writing.
	Create(name string) (io.WriteCloser, error)
	// List lists the log files, sorted by name.
	List() ([]domain.LogFile, error)
	// Open opens an existing log file for reading; it fails with an
	// *apperrors.NotFoundError for a name that is not in List.
	Open(name string) (io.ReadCloser, error)
	// Dir is where the logs live, for the messages that point a human there.
	Dir() string
}

// Worktreer locates the git worktree of each slice.
type Worktreer interface {
	// Path is the worktree directory of the slice with that id.
	Path(id string) string
}

// Coder is the coding agent.
type Coder interface {
	// Code runs one agent turn. When the agent fails after starting a session,
	// the result still carries its SessionID. It fails with an
	// *apperrors.UsageLimitError when the account's usage limit is reached.
	Code(ctx context.Context, req domain.CodeRequest) (domain.CodeResult, error)
}

// RepoManager is git on the target repository and its worktrees.
type RepoManager interface {
	// Fetch updates the remote-tracking branches of remote.
	Fetch(ctx context.Context, remote string) error
	// RefExists reports whether ref (e.g. refs/remotes/origin/x) exists.
	RefExists(ctx context.Context, ref string) bool
	// EnsureWorktree makes path a worktree on branch: it reuses an existing
	// worktree, then a local or remote branch, and only then creates the
	// branch from remote/base.
	EnsureWorktree(ctx context.Context, path, branch, remote, base string) error
	// RemoveWorktree removes the worktree at path, if there is one.
	RemoveWorktree(ctx context.Context, path string) error
	// DeleteBranch deletes a local branch, if it exists.
	DeleteBranch(ctx context.Context, branch string) error
	// ChangedPaths lists the uncommitted changes in dir.
	ChangedPaths(ctx context.Context, dir string) ([]string, error)
	// CommitAll commits every change in dir with message.
	CommitAll(ctx context.Context, dir, message string) error
	// CommitsAhead counts the commits of HEAD in dir that ref lacks.
	CommitsAhead(ctx context.Context, dir, ref string) (int, error)
	// DiffNames lists the files changed in rangeSpec (e.g. base...HEAD).
	DiffNames(ctx context.Context, dir, rangeSpec string) ([]string, error)
	// FastForward moves HEAD in dir to ref, failing if that is not a fast-forward.
	FastForward(ctx context.Context, dir, ref string) error
	// Push pushes branch from dir to remote.
	Push(ctx context.Context, dir, remote, branch string) error
}

// PullRequester is the code host: pull requests, reviews and comments.
type PullRequester interface {
	// FindOpenPR returns the open pull request whose head is branch, if any.
	FindOpenPR(ctx context.Context, branch string) (domain.PullRequest, bool, error)
	// CreatePR opens a pull request.
	CreatePR(ctx context.Context, pr domain.NewPullRequest) (domain.PullRequest, error)
	// GetPR reads a pull request by number.
	GetPR(ctx context.Context, number int) (domain.PullRequest, error)
	// ListReviews lists every review of a pull request.
	ListReviews(ctx context.Context, number int) ([]domain.Review, error)
	// ListReviewComments lists every inline review comment of a pull request.
	ListReviewComments(ctx context.Context, number int) ([]domain.ReviewComment, error)
	// Comment posts a comment on a pull request.
	Comment(ctx context.Context, number int, body string) error
}

// CheckRunner runs the commands of the config: checks and preflight.
type CheckRunner interface {
	// Run runs commands in dir in order, with the secrets removed from their
	// environment, and stops at the first failure.
	Run(ctx context.Context, dir string, commands []domain.CheckCommand) domain.CheckReport
	// Preflight runs commands in dir and fails on the first one that fails,
	// with its output.
	Preflight(ctx context.Context, dir string, commands []string) error
}
