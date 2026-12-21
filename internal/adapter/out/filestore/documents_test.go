package filestore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSDD(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "docs", "design.md"), "# Design\n")
	doc, err := NewDocumentStore(root, "docs/design.md").SDD()
	if err != nil {
		t.Fatal(err)
	}
	if doc.Path != "docs/design.md" || doc.Content != "# Design\n" || doc.ModTime.IsZero() {
		t.Fatalf("doc = %+v", doc)
	}

	// A missing SDD fails with the stat error split has always printed.
	_, err = NewDocumentStore(root, "docs/missing.md").SDD()
	if want := "stat " + filepath.Join(root, "docs", "missing.md") + ": no such file or directory"; err == nil || err.Error() != want {
		t.Fatalf("missing: err = %v, want %q", err, want)
	}
}

func TestSDDRefusesNonLocalPaths(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	outside := filepath.Join(base, "x")
	writeFile(t, filepath.Join(root, "README.md"), "repo")
	writeFile(t, outside, "secret outside the repository")
	for _, sdd := range []string{"../x", outside, "/etc/x", "docs/../../x", ""} {
		doc, err := NewDocumentStore(root, sdd).SDD()
		if err == nil || !strings.Contains(err.Error(), "must be a path inside the repository") {
			t.Errorf("sdd %q: err = %v", sdd, err)
		}
		if doc.Content != "" {
			t.Errorf("sdd %q: read %q", sdd, doc.Content)
		}
	}
}

func TestSplitNotes(t *testing.T) {
	root := t.TempDir()
	store := NewDocumentStore(root, "")
	doc, err := store.SplitNotes()
	if err != nil || doc.Content != "" || doc.Path != "" {
		t.Fatalf("no notes: doc = %+v, err = %v", doc, err)
	}
	writeFile(t, filepath.Join(root, ".orchestrator", "split-notes.md"), "small slices")
	doc, err = store.SplitNotes()
	if err != nil || doc.Content != "small slices" || doc.Path != ".orchestrator/split-notes.md" {
		t.Fatalf("notes: doc = %+v, err = %v", doc, err)
	}
}

func TestSpecReadsFromRootAndWorktree(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".orchestrator", "specs", "0.1.md"), "root copy")
	wt := NewWorktrees(root).Path("0.1")
	writeFile(t, filepath.Join(wt, ".orchestrator", "specs", "0.1.md"), "worktree copy")
	store := NewDocumentStore(root, "")

	doc, err := store.Spec(wt, ".orchestrator/specs/0.1.md")
	if err != nil || doc.Content != "worktree copy" || doc.Path != ".orchestrator/specs/0.1.md" {
		t.Fatalf("worktree: doc = %+v, err = %v", doc, err)
	}
	doc, err = store.Spec(root, ".orchestrator/specs/0.1.md")
	if err != nil || doc.Content != "root copy" {
		t.Fatalf("root: doc = %+v, err = %v", doc, err)
	}

	// A missing spec fails with the open error, which run wraps as before.
	_, err = store.Spec(wt, ".orchestrator/specs/0.2.md")
	if want := "open " + filepath.Join(wt, ".orchestrator", "specs", "0.2.md") + ": no such file or directory"; err == nil || err.Error() != want {
		t.Fatalf("missing: err = %v, want %q", err, want)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: err = %v, want fs.ErrNotExist", err)
	}
}

func TestSpecRefusesPathsOutsideSpecs(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	writeFile(t, filepath.Join(root, ".orchestrator", "config.json"), "{}")
	writeFile(t, filepath.Join(root, "main.go"), "package main")
	writeFile(t, filepath.Join(base, "outside.md"), "outside")
	store := NewDocumentStore(root, "")
	for _, p := range []string{
		".orchestrator/config.json",
		".orchestrator/specs/../config.json",
		"main.go",
		"../outside.md",
		filepath.Join(base, "outside.md"),
		".orchestrator/specsx/a.md",
		"",
	} {
		doc, err := store.Spec(root, p)
		if err == nil || !strings.Contains(err.Error(), "must be a file under .orchestrator/specs/") {
			t.Errorf("spec %q: err = %v", p, err)
		}
		if doc.Content != "" {
			t.Errorf("spec %q: read %q", p, doc.Content)
		}
		if err := store.StatSpec(p); err == nil {
			t.Errorf("StatSpec(%q) accepted it", p)
		}
	}
}

func TestSpecRefusesOtherDirectories(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	other := filepath.Join(base, "other")
	writeFile(t, filepath.Join(other, ".orchestrator", "specs", "0.1.md"), "other repo")
	nested := filepath.Join(root, ".orchestrator", "worktrees", "0.1", "sub")
	writeFile(t, filepath.Join(nested, ".orchestrator", "specs", "0.1.md"), "nested")
	store := NewDocumentStore(root, "")
	for _, dir := range []string{other, nested, filepath.Join(root, ".orchestrator", "worktrees"), filepath.Join(root, "..")} {
		if doc, err := store.Spec(dir, ".orchestrator/specs/0.1.md"); err == nil || doc.Content != "" {
			t.Errorf("dir %q: doc = %+v, err = %v", dir, doc, err)
		}
	}
}

func TestStatSpec(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".orchestrator", "specs", "0.1.md"), "spec")
	store := NewDocumentStore(root, "")
	if err := store.StatSpec(".orchestrator/specs/0.1.md"); err != nil {
		t.Fatal(err)
	}
	err := store.StatSpec(".orchestrator/specs/0.2.md")
	if want := "stat " + filepath.Join(root, ".orchestrator", "specs", "0.2.md") + ": no such file or directory"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}
