// Package filestore owns every file under .orchestrator/ (config, plan,
// specs, state, lock, logs, worktree locations) plus the design document.
// The JSON shapes of those files live here; the domain stays tag-free.
package filestore

import "path/filepath"

// workspace locates the orchestrator's files inside the target repository.
type workspace struct {
	root string
}

const orchestratorDir = ".orchestrator"

func (w workspace) path(parts ...string) string {
	return filepath.Join(append([]string{w.root, orchestratorDir}, parts...)...)
}

func (w workspace) configPath() string            { return w.path("config.json") }
func (w workspace) planPath() string              { return w.path("plan.json") }
func (w workspace) statePath() string             { return w.path("state.json") }
func (w workspace) lockPath() string              { return w.path("run.lock") }
func (w workspace) splitNotesPath() string        { return w.path("split-notes.md") }
func (w workspace) specsDir() string              { return w.path("specs") }
func (w workspace) logsDir() string               { return w.path("logs") }
func (w workspace) worktreesDir() string          { return w.path("worktrees") }
func (w workspace) worktreePath(id string) string { return w.path("worktrees", id) }
func (w workspace) gitignorePath() string         { return filepath.Join(w.root, ".gitignore") }
