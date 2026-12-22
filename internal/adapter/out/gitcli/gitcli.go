// Package gitcli drives the git CLI: one worktree per slice, so the agent never
// touches the main checkout.
package gitcli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

var _ out.RepoManager = (*Repo)(nil)

// Repo is the main checkout. Pushes use the user's own git credentials
// (SSH agent or credential helper), not the GitHub API token.
type Repo struct {
	dir string
}

func (r *Repo) git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

func (r *Repo) Fetch(ctx context.Context, remote string) error {
	_, err := r.git(ctx, r.dir, "fetch", "--prune", remote)
	return err
}

func (r *Repo) RefExists(ctx context.Context, ref string) bool {
	_, err := r.git(ctx, r.dir, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

// EnsureWorktree makes path a worktree on branch. It reuses an existing
// worktree, then an existing local or remote branch, and only then creates
// the branch from remote/base.
func (r *Repo) EnsureWorktree(ctx context.Context, path, branch, remote, base string) error {
	if _, err := os.Stat(filepath.Join(path, ".git")); err == nil {
		return nil
	}
	if _, err := r.git(ctx, r.dir, "worktree", "prune"); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var err error
	switch {
	case r.RefExists(ctx, "refs/heads/"+branch):
		_, err = r.git(ctx, r.dir, "worktree", "add", path, branch)
	case r.RefExists(ctx, "refs/remotes/"+remote+"/"+branch):
		_, err = r.git(ctx, r.dir, "worktree", "add", "--no-track", "-b", branch, path, remote+"/"+branch)
	default:
		_, err = r.git(ctx, r.dir, "worktree", "add", "--no-track", "-b", branch, path, remote+"/"+base)
	}
	return err
}

func (r *Repo) RemoveWorktree(ctx context.Context, path string) error {
	if _, err := os.Stat(path); err != nil {
		_, err := r.git(ctx, r.dir, "worktree", "prune")
		return err
	}
	_, err := r.git(ctx, r.dir, "worktree", "remove", "--force", path)
	return err
}

// DeleteBranch deletes a local branch, if it exists. The remote branch is left alone.
func (r *Repo) DeleteBranch(ctx context.Context, branch string) error {
	if !r.RefExists(ctx, "refs/heads/"+branch) {
		return nil
	}
	_, err := r.git(ctx, r.dir, "branch", "-D", branch)
	return err
}

// ChangedPaths lists uncommitted changes in dir, untracked files included.
func (r *Repo) ChangedPaths(ctx context.Context, dir string) ([]string, error) {
	out, err := r.git(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	return parsePorcelain(out), nil
}

func parsePorcelain(out string) []string {
	var paths []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 4 {
			continue
		}
		paths = append(paths, entry[3:])
		if entry[0] == 'R' || entry[0] == 'C' { // rename/copy: the source path follows
			if i+1 < len(fields) && fields[i+1] != "" {
				paths = append(paths, fields[i+1])
			}
			i++
		}
	}
	return paths
}

func (r *Repo) CommitAll(ctx context.Context, dir, message string) error {
	if _, err := r.git(ctx, dir, "add", "-A"); err != nil {
		return err
	}
	_, err := r.git(ctx, dir, "commit", "--quiet", "-m", message)
	return err
}

// CommitsAhead counts commits on HEAD that ref does not have.
func (r *Repo) CommitsAhead(ctx context.Context, dir, ref string) (int, error) {
	out, err := r.git(ctx, dir, "rev-list", "--count", ref+"..HEAD")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// DiffNames lists the files changed by the commits in rangeSpec (e.g. origin/main...HEAD).
func (r *Repo) DiffNames(ctx context.Context, dir, rangeSpec string) ([]string, error) {
	out, err := r.git(ctx, dir, "diff", "--name-only", "-z", rangeSpec)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range strings.Split(out, "\x00") {
		if n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}

// FastForward brings in commits someone else pushed to the branch, such as
// a fix you made yourself in the pull request. It fails if the histories diverged.
func (r *Repo) FastForward(ctx context.Context, dir, ref string) error {
	_, err := r.git(ctx, dir, "merge", "--ff-only", "--quiet", ref)
	return err
}

func (r *Repo) Push(ctx context.Context, dir, remote, branch string) error {
	_, err := r.git(ctx, dir, "push", "--quiet", "-u", remote, branch)
	return err
}

// New returns git on the main checkout in dir.
func New(dir string) *Repo {
	return &Repo{dir: dir}
}
