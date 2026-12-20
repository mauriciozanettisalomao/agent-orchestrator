// Package task models a slice of work: what it is (Spec, from the plan a human
// reviewed) and how far the orchestrator got with it (State).
package task

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Status string

const (
	StatusPending      Status = "pending"      // not started; waits for its dependencies
	StatusImplementing Status = "implementing" // agent is writing the first version
	StatusPROpen       Status = "pr_open"      // pull request open, waiting for review or merge
	StatusRevising     Status = "revising"     // agent is addressing review feedback
	StatusMerged       Status = "merged"       // done; unblocks dependents
	StatusNeedsHuman   Status = "needs_human"  // stopped; see LastError, then `retry`
)

var transitions = map[Status][]Status{
	StatusPending:      {StatusImplementing},
	StatusImplementing: {StatusPROpen, StatusNeedsHuman},
	StatusPROpen:       {StatusRevising, StatusMerged, StatusNeedsHuman},
	StatusRevising:     {StatusPROpen, StatusNeedsHuman},
	StatusNeedsHuman:   {StatusPending, StatusPROpen, StatusMerged},
}

// Spec is one slice as written in plan.json.
type Spec struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	SpecFile  string   `json:"spec"`
	DependsOn []string `json:"depends_on"`
	// Checks names entries of config.json's "checks". The plan can only name
	// them: the commands themselves live in the human-owned config.
	Checks []string `json:"checks"`
}

// State is the orchestrator's progress on one slice, kept in state.json.
type State struct {
	ID       string `json:"id"`
	Status   Status `json:"status"`
	Branch   string `json:"branch,omitempty"`
	PRNumber int    `json:"pr_number,omitempty"`
	PRURL    string `json:"pr_url,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	// SessionID is the agent conversation of the phase in progress, so an
	// interrupted run resumes it instead of starting over.
	SessionID string `json:"session_id,omitempty"`
	// AgentReply is the agent's final reply once the checks passed, kept until
	// it is published (PR description or review comment). While it is set, a
	// rerun only publishes: it never runs the agent again.
	AgentReply       string    `json:"agent_reply,omitempty"`
	CostUSD          float64   `json:"cost_usd,omitempty"`
	HandledReviewIDs []int64   `json:"handled_review_ids,omitempty"`
	PendingReviewIDs []int64   `json:"pending_review_ids,omitempty"`
	LastError        string    `json:"last_error,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func (s *State) MoveTo(next Status, now time.Time) error {
	for _, allowed := range transitions[s.Status] {
		if allowed == next {
			s.Status = next
			s.UpdatedAt = now
			return nil
		}
	}
	return fmt.Errorf("task %s: cannot move from %s to %s", s.ID, s.Status, next)
}

// Fail stops the task until a human runs retry.
func (s *State) Fail(reason string, now time.Time) error {
	if err := s.MoveTo(StatusNeedsHuman, now); err != nil {
		return err
	}
	s.LastError = reason
	return nil
}

// Retry resumes a stopped task: back to review if it has a pull request,
// otherwise back to pending so the next run implements it again.
func (s *State) Retry(now time.Time) error {
	if s.Status != StatusNeedsHuman {
		return fmt.Errorf("task %s is %s; only %s tasks can be retried", s.ID, s.Status, StatusNeedsHuman)
	}
	next := StatusPending
	if s.PRNumber != 0 {
		next = StatusPROpen
	}
	if err := s.MoveTo(next, now); err != nil {
		return err
	}
	s.LastError = ""
	s.Attempts = 0
	s.SessionID = "" // a retry starts a fresh conversation over the files left behind
	s.AgentReply = ""
	s.PendingReviewIDs = nil // unhandled reviews are picked up again
	return nil
}

// Reset discards a task's work so the next run implements it again from the
// base branch: for a spec that was rewritten, or a pull request closed without
// merging. It keeps the cost spent so far. The caller removes the worktree and
// the local branch.
func (s *State) Reset(now time.Time) error {
	switch s.Status {
	case StatusNeedsHuman, StatusPROpen:
	default:
		return fmt.Errorf("task %s is %s; only %s or %s tasks can be reset", s.ID, s.Status, StatusNeedsHuman, StatusPROpen)
	}
	*s = State{ID: s.ID, Status: StatusPending, CostUSD: s.CostUSD, UpdatedAt: now}
	return nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// BranchName is the branch a slice is implemented on, e.g. slice/0.1a-skeleton-ci.
func BranchName(spec Spec) string {
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(spec.Title), "-"), "-")
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-")
	}
	id := strings.ToLower(spec.ID)
	if slug == "" {
		return "slice/" + id
	}
	return "slice/" + id + "-" + slug
}
