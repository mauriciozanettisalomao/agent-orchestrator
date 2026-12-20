// Package store persists task state to a JSON file and serializes runs.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

// stateFile is the shape of state.json: {"version":1,"tasks":{"<id>":State}}.
type stateFile struct {
	Version int                   `json:"version"`
	Tasks   map[string]*stateJSON `json:"tasks"`
}

// stateJSON is one domain.State as written in state.json. The field order and
// tags are the file format: changing them changes the bytes on disk.
type stateJSON struct {
	ID               string        `json:"id"`
	Status           domain.Status `json:"status"`
	Branch           string        `json:"branch,omitempty"`
	PRNumber         int           `json:"pr_number,omitempty"`
	PRURL            string        `json:"pr_url,omitempty"`
	Attempts         int           `json:"attempts,omitempty"`
	SessionID        string        `json:"session_id,omitempty"`
	AgentReply       string        `json:"agent_reply,omitempty"`
	CostUSD          float64       `json:"cost_usd,omitempty"`
	HandledReviewIDs []int64       `json:"handled_review_ids,omitempty"`
	PendingReviewIDs []int64       `json:"pending_review_ids,omitempty"`
	LastError        string        `json:"last_error,omitempty"`
	UpdatedAt        time.Time     `json:"updated_at"`
}

func toJSON(s *domain.State) *stateJSON {
	if s == nil {
		return nil
	}
	return &stateJSON{
		ID: s.ID, Status: s.Status, Branch: s.Branch, PRNumber: s.PRNumber, PRURL: s.PRURL,
		Attempts: s.Attempts, SessionID: s.SessionID, AgentReply: s.AgentReply, CostUSD: s.CostUSD,
		HandledReviewIDs: s.HandledReviewIDs, PendingReviewIDs: s.PendingReviewIDs,
		LastError: s.LastError, UpdatedAt: s.UpdatedAt,
	}
}

func (j *stateJSON) domain() *domain.State {
	if j == nil {
		return nil
	}
	return &domain.State{
		ID: j.ID, Status: j.Status, Branch: j.Branch, PRNumber: j.PRNumber, PRURL: j.PRURL,
		Attempts: j.Attempts, SessionID: j.SessionID, AgentReply: j.AgentReply, CostUSD: j.CostUSD,
		HandledReviewIDs: j.HandledReviewIDs, PendingReviewIDs: j.PendingReviewIDs,
		LastError: j.LastError, UpdatedAt: j.UpdatedAt,
	}
}

// Load returns an empty map when the file does not exist yet.
func Load(path string) (map[string]*domain.State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]*domain.State{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f stateFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	states := make(map[string]*domain.State, len(f.Tasks))
	for id, st := range f.Tasks {
		states[id] = st.domain()
	}
	return states, nil
}

// Save writes atomically (temp file + rename), so a crash never leaves a
// half-written state file behind.
func Save(path string, states map[string]*domain.State) error {
	f := stateFile{Version: 1}
	if states != nil {
		f.Tasks = make(map[string]*stateJSON, len(states))
		for id, st := range states {
			f.Tasks[id] = toJSON(st)
		}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Lock takes an exclusive, non-blocking lock so two runs (say, an overlapping
// cron) never work on the same state. The OS releases it if the process dies.
// When another run holds it, the error is an *apperrors.LockHeldError.
func Lock(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, &apperrors.LockHeldError{Path: path}
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
