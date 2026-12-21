package filestore

import "github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"

var _ out.Worktreer = (*Worktrees)(nil)

// Worktrees locates the slices' git worktrees: .orchestrator/worktrees/<id>.
// The id is validated by the plan (domain.Plan.Validate) before it gets here.
type Worktrees struct {
	ws workspace
}

func (w *Worktrees) Path(id string) string { return w.ws.worktreePath(id) }

// NewWorktrees returns the worktree locations of the repository at root.
func NewWorktrees(root string) *Worktrees {
	return &Worktrees{ws: workspace{root: root}}
}
