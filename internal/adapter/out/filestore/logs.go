package filestore

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

var _ out.LogStorer = (*LogStore)(nil)

// LogStore keeps the logs in .orchestrator/logs/: a 0700 directory of 0600
// files, since transcripts hold whatever the agent read.
type LogStore struct {
	ws workspace
}

// Create opens a new log file for appending, creating the directory first.
// name must be a plain base name.
func (l *LogStore) Create(name string) (io.WriteCloser, error) {
	if err := checkLogName(name); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(l.ws.logsDir(), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(l.ws.logsDir(), name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// List lists the regular files of the logs directory, sorted by name; none
// when the directory does not exist yet.
func (l *LogStore) List() ([]domain.LogFile, error) {
	entries, err := os.ReadDir(l.ws.logsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []domain.LogFile
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // removed meanwhile
		}
		files = append(files, domain.LogFile{Name: e.Name(), Size: info.Size(), ModTime: info.ModTime()})
	}
	return files, nil
}

// Open opens a log file for reading. Only a base name that List returns is
// accepted, so no other path can be opened through it.
func (l *LogStore) Open(name string) (io.ReadCloser, error) {
	if checkLogName(name) != nil {
		return nil, &apperrors.NotFoundError{Kind: "log", ID: name}
	}
	files, err := l.List()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Name == name {
			return os.Open(filepath.Join(l.ws.logsDir(), name))
		}
	}
	return nil, &apperrors.NotFoundError{Kind: "log", ID: name}
}

func (l *LogStore) Dir() string { return l.ws.logsDir() }

func checkLogName(name string) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return fmt.Errorf("log name %q must be a plain file name", name)
	}
	return nil
}

// NewLogStore returns the log store of the repository at root.
func NewLogStore(root string) *LogStore {
	return &LogStore{ws: workspace{root: root}}
}
