package filestore

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

func TestLogCreateModes(t *testing.T) {
	root := t.TempDir()
	logs := NewLogStore(root)
	if want := filepath.Join(root, ".orchestrator", "logs"); logs.Dir() != want {
		t.Fatalf("Dir = %q, want %q", logs.Dir(), want)
	}
	w, err := logs.Create("20261221T101112Z-0.1-implement-1-agent.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "{}\n"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(logs.Dir(), "20261221T101112Z-0.1-implement-1-agent.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("log file mode = %o, want 600", mode)
	}
	dir, err := os.Stat(logs.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if mode := dir.Mode().Perm(); mode != 0o700 {
		t.Fatalf("logs dir mode = %o, want 700", mode)
	}
}

func TestLogListAndOpen(t *testing.T) {
	root := t.TempDir()
	logs := NewLogStore(root)
	if files, err := logs.List(); err != nil || len(files) != 0 {
		t.Fatalf("no logs dir: files = %v, err = %v", files, err)
	}
	for _, name := range []string{"b-checks.log", "a-split.jsonl"} {
		w, err := logs.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, name)
		w.Close()
	}
	if err := os.Mkdir(filepath.Join(logs.Dir(), "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := logs.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Name != "a-split.jsonl" || files[1].Name != "b-checks.log" || files[1].Size != int64(len("b-checks.log")) {
		t.Fatalf("files = %+v", files)
	}

	r, err := logs.Open("b-checks.log")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	r.Close()
	if string(data) != "b-checks.log" {
		t.Fatalf("content = %q", data)
	}

	writeFile(t, filepath.Join(root, ".orchestrator", "state.json"), "{}")
	for _, name := range []string{"missing.log", "../state.json", "subdir", "/etc/passwd", ""} {
		var nf *apperrors.NotFoundError
		if _, err := logs.Open(name); !errors.As(err, &nf) {
			t.Errorf("Open(%q): err = %v, want *apperrors.NotFoundError", name, err)
		}
	}
}

func TestLogCreateRefusesPaths(t *testing.T) {
	logs := NewLogStore(t.TempDir())
	for _, name := range []string{"../state.json", "a/b.log", "/tmp/x.log", ""} {
		if w, err := logs.Create(name); err == nil {
			w.Close()
			t.Errorf("Create(%q) accepted it", name)
		}
	}
}
