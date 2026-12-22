package filestore

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

var _ out.DocumentReader = (*DocumentStore)(nil)

// DocumentStore reads the markdown files the core needs, and no other path
// (§9): the design document named in config.json, which must stay inside the
// repository; the split notes; and spec files under .orchestrator/specs/,
// from the repository root or a slice's worktree.
type DocumentStore struct {
	ws  workspace
	sdd string // from config.json, relative to the root
}

// SDD reads the design document. A path that leaves the repository is
// refused before anything is opened.
func (d *DocumentStore) SDD() (domain.Document, error) {
	if !filepath.IsLocal(d.sdd) {
		return domain.Document{}, fmt.Errorf("sdd %q must be a path inside the repository", d.sdd)
	}
	full := filepath.Join(d.ws.root, d.sdd)
	// Stat first: its error is the one split has always printed.
	if _, err := os.Stat(full); err != nil {
		return domain.Document{}, err
	}
	return readDocument(full, d.sdd)
}

// SplitNotes reads .orchestrator/split-notes.md; an empty Document when
// there is none.
func (d *DocumentStore) SplitNotes() (domain.Document, error) {
	doc, err := readDocument(d.ws.splitNotesPath(), filepath.ToSlash(filepath.Join(orchestratorDir, "split-notes.md")))
	if errors.Is(err, fs.ErrNotExist) {
		return domain.Document{}, nil
	}
	return doc, err
}

// Spec reads a spec file from dir, which must be the repository root or a
// slice's worktree.
func (d *DocumentStore) Spec(dir, path string) (domain.Document, error) {
	if err := checkSpecPath(path); err != nil {
		return domain.Document{}, err
	}
	if !d.isCheckout(dir) {
		return domain.Document{}, fmt.Errorf("%s is neither the repository nor a slice worktree", dir)
	}
	return readDocument(filepath.Join(dir, path), path)
}

// StatSpec checks that a spec file exists in the repository root.
func (d *DocumentStore) StatSpec(path string) error {
	if err := checkSpecPath(path); err != nil {
		return err
	}
	_, err := os.Stat(filepath.Join(d.ws.root, path))
	return err
}

// checkSpecPath accepts only a relative path under .orchestrator/specs/ that
// does not climb out of it.
func checkSpecPath(path string) error {
	if !filepath.IsLocal(path) || !strings.HasPrefix(filepath.ToSlash(filepath.Clean(path)), domain.SpecsDir) {
		return fmt.Errorf("spec %q must be a file under %s", path, domain.SpecsDir)
	}
	return nil
}

// isCheckout reports whether dir is the repository root or one slice's
// worktree directory (.orchestrator/worktrees/<id>).
func (d *DocumentStore) isCheckout(dir string) bool {
	dir = filepath.Clean(dir)
	if dir == filepath.Clean(d.ws.root) {
		return true
	}
	rel, err := filepath.Rel(d.ws.worktreesDir(), dir)
	return err == nil && filepath.IsLocal(rel) && !strings.ContainsRune(rel, filepath.Separator)
}

// readDocument reads the file at full; rel is the path the Document reports.
func readDocument(full, rel string) (domain.Document, error) {
	f, err := os.Open(full)
	if err != nil {
		return domain.Document{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return domain.Document{}, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return domain.Document{}, err
	}
	return domain.Document{Path: filepath.ToSlash(rel), Content: string(data), ModTime: info.ModTime()}, nil
}

// NewDocumentStore returns the document reader of the repository at root;
// sdd is the design document's path from config.json (empty when unset).
func NewDocumentStore(root, sdd string) *DocumentStore {
	return &DocumentStore{ws: workspace{root: root}, sdd: sdd}
}
