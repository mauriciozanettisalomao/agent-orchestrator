package domain

import (
	"io"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

// PullRequest is a pull request as the core sees it.
type PullRequest struct {
	Number int
	URL    string
	State  string // open or closed
	Merged bool
}

// NewPullRequest is what opening a pull request needs.
type NewPullRequest struct {
	Title string
	Head  string
	Base  string
	Body  string
	Draft bool
}

// CodeRequest is one turn of the coding agent.
type CodeRequest struct {
	Dir    string
	Prompt string
	// AllowedTools, when not nil, is the tool allowlist of this turn; anything
	// else is denied. split and run allow different tools.
	AllowedTools []string
	// ResumeSession, when set, continues that conversation, so the agent
	// keeps the context of its earlier attempt.
	ResumeSession string
	// Transcript, when set, receives every event as it arrives, so a long run
	// can be followed with tail -f.
	Transcript io.Writer
	// OnToolUse, when set, is called for every tool call the agent makes.
	OnToolUse func(tool, detail string)
	// OnSession, when set, is called as soon as the session ID is known (the
	// first event), so the caller can persist it before the run ends.
	OnSession func(id string)
}

// CodeResult is what a turn of the coding agent produced. When the agent
// fails after starting a session, it still carries the SessionID.
type CodeResult struct {
	Text      string
	SessionID string
	CostUSD   float64
	Turns     int
	Subtype   string
	// DeniedTools names the tools the agent tried outside its allowlist. A
	// recurring entry means the allowlist is too tight, or the agent is wandering.
	DeniedTools []string
}

// CheckCommand is one command of a named check from the config.
type CheckCommand struct {
	Check   string // the check's name, e.g. "go"
	Command string
}

// CheckReport is the outcome of running a slice's check commands in order,
// stopping at the first failure.
type CheckReport struct {
	Passed bool
	Output string // each command and its output, as written to the checks log
}

// LogFile is one file of the logs directory. Slice 1.3 adds what its name
// says (kind, slice, phase, attempt, time).
type LogFile struct {
	Name    string // base name; the only handle LogStorer.Open accepts
	Size    int64
	ModTime time.Time
}

// Document is a markdown file the core reads: the design document, the split
// notes or a spec.
type Document struct {
	Path    string // relative to the repository root
	Content string
	ModTime time.Time
}

// LockHolder is the process holding the run lock (pid, command, args, start
// time). It is filled from slice 1.1 on. The struct is declared in apperrors,
// because LockHeldError carries it and the domain imports apperrors.
type LockHolder = apperrors.LockHolder
