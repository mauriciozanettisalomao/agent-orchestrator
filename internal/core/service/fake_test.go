package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

// In-memory fakes of every driven port. Each one records what the service
// asked of it, so tests assert on calls and saved snapshots, never on real
// files, processes or the network.

var (
	_ out.ConfigStorer   = (*fakeConfigs)(nil)
	_ out.PlanReader     = (*fakePlans)(nil)
	_ out.StateStorer    = (*fakeStates)(nil)
	_ out.Locker         = (*fakeLocker)(nil)
	_ out.DocumentReader = (*fakeDocs)(nil)
	_ out.LogStorer      = (*fakeLogs)(nil)
	_ out.Worktreer      = fakeWorktrees{}
	_ out.Coder          = (*fakeCoder)(nil)
	_ out.RepoManager    = (*fakeRepo)(nil)
	_ out.PullRequester  = (*fakeGitHub)(nil)
	_ out.CheckRunner    = (*fakeChecks)(nil)
)

// discardLogger is a logger for tests that do not look at the log.
func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeConfigs holds one config. Exists is true once a config is set or created.
type fakeConfigs struct {
	cfg       domain.Config
	exists    bool
	loadErr   error
	createErr error
	created   []domain.Config
}

func (f *fakeConfigs) Load() (domain.Config, error) {
	if f.loadErr != nil {
		return domain.Config{}, f.loadErr
	}
	return f.cfg, nil
}

func (f *fakeConfigs) Create(cfg domain.Config) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, cfg)
	f.cfg, f.exists = cfg, true
	return nil
}

func (f *fakeConfigs) Exists() bool { return f.exists }
func (f *fakeConfigs) Path() string { return "/repo/.orchestrator/config.json" }

// fakePlans holds one plan. read, when set, replaces it on Read (e.g. the plan
// the planner drafted during split).
type fakePlans struct {
	plan           domain.Plan
	exists         bool
	readErr        error
	specsDirErr    error
	specsDirCalled bool
	read           func() domain.Plan
}

func (f *fakePlans) Read() (domain.Plan, error) {
	if f.readErr != nil {
		return domain.Plan{}, f.readErr
	}
	if f.read != nil {
		return f.read(), nil
	}
	return f.plan, nil
}

func (f *fakePlans) Exists() bool { return f.exists }
func (f *fakePlans) Path() string { return "/repo/.orchestrator/plan.json" }

func (f *fakePlans) CreateSpecsDir() error {
	f.specsDirCalled = true
	return f.specsDirErr
}

// fakeStates keeps the states as a deep copy and records each saved snapshot
// (also deep copies), so a later change by the service cannot alter them.
type fakeStates struct {
	states  map[string]*domain.State
	loadErr error
	saveErr error
	saved   []map[string]*domain.State
}

func copyStates(states map[string]*domain.State) map[string]*domain.State {
	c := make(map[string]*domain.State, len(states))
	for id, st := range states {
		s := *st
		s.HandledReviewIDs = slices.Clone(st.HandledReviewIDs)
		s.PendingReviewIDs = slices.Clone(st.PendingReviewIDs)
		c[id] = &s
	}
	return c
}

func (f *fakeStates) Load() (map[string]*domain.State, error) {
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	return copyStates(f.states), nil
}

func (f *fakeStates) Save(states map[string]*domain.State) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.states = copyStates(states)
	f.saved = append(f.saved, copyStates(states))
	return nil
}

// last is the last saved snapshot, nil when nothing was saved.
func (f *fakeStates) last() map[string]*domain.State {
	if len(f.saved) == 0 {
		return nil
	}
	return f.saved[len(f.saved)-1]
}

// fakeLocker records every Lock call; held makes Lock fail as when another
// command holds the lock.
type fakeLocker struct {
	held     bool
	calls    []lockCall
	unlocked int
}

type lockCall struct {
	command string
	args    []string
}

func (f *fakeLocker) Lock(command string, args []string) (func(), error) {
	f.calls = append(f.calls, lockCall{command, slices.Clone(args)})
	if f.held {
		return nil, &apperrors.LockHeldError{Path: "/repo/.orchestrator/run.lock"}
	}
	return func() { f.unlocked++ }, nil
}

// fakeDocs serves the design document, the split notes and the specs from
// memory. A spec path not in specs is missing.
type fakeDocs struct {
	sdd    domain.Document
	sddErr error
	notes  domain.Document
	specs  map[string]string // path → content
}

func (f *fakeDocs) SDD() (domain.Document, error) {
	if f.sddErr != nil {
		return domain.Document{}, f.sddErr
	}
	return f.sdd, nil
}

func (f *fakeDocs) SplitNotes() (domain.Document, error) { return f.notes, nil }

func (f *fakeDocs) Spec(_, path string) (domain.Document, error) {
	content, ok := f.specs[path]
	if !ok {
		return domain.Document{}, fmt.Errorf("open %s: no such file or directory", path)
	}
	return domain.Document{Path: path, Content: content}, nil
}

func (f *fakeDocs) StatSpec(path string) error {
	if _, ok := f.specs[path]; !ok {
		return fmt.Errorf("stat %s: no such file or directory", path)
	}
	return nil
}

// fakeLogs keeps every log in an in-memory buffer.
type fakeLogs struct {
	files     map[string]*bytes.Buffer
	createErr error
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func (f *fakeLogs) Create(name string) (io.WriteCloser, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.files == nil {
		f.files = map[string]*bytes.Buffer{}
	}
	b := &bytes.Buffer{}
	f.files[name] = b
	return nopWriteCloser{b}, nil
}

func (f *fakeLogs) List() ([]domain.LogFile, error) {
	var files []domain.LogFile
	for _, name := range slices.Sorted(maps.Keys(f.files)) {
		files = append(files, domain.LogFile{Name: name, Size: int64(f.files[name].Len())})
	}
	return files, nil
}

func (f *fakeLogs) Open(name string) (io.ReadCloser, error) {
	b, ok := f.files[name]
	if !ok {
		return nil, &apperrors.NotFoundError{Kind: "log", ID: name}
	}
	return io.NopCloser(bytes.NewReader(b.Bytes())), nil
}

func (f *fakeLogs) Dir() string { return "/repo/.orchestrator/logs" }

// names lists the log files created, sorted.
func (f *fakeLogs) names() []string { return slices.Sorted(maps.Keys(f.files)) }

// fakeWorktrees puts every worktree under /repo/.orchestrator/worktrees.
type fakeWorktrees struct{}

func (fakeWorktrees) Path(id string) string { return "/repo/.orchestrator/worktrees/" + id }

// fakeCoder returns its scripted results in order and records every request.
// A call beyond the script returns an error.
type fakeCoder struct {
	script   []coderTurn
	requests []domain.CodeRequest
	// onCode, when set, runs during each call (e.g. the planner writing files).
	onCode func(req domain.CodeRequest)
}

type coderTurn struct {
	res domain.CodeResult
	err error
}

func (f *fakeCoder) Code(_ context.Context, req domain.CodeRequest) (domain.CodeResult, error) {
	f.requests = append(f.requests, req)
	if f.onCode != nil {
		f.onCode(req)
	}
	n := len(f.requests)
	if n > len(f.script) {
		return domain.CodeResult{}, fmt.Errorf("fake coder: unexpected call %d", n)
	}
	turn := f.script[n-1]
	if turn.res.SessionID != "" && req.OnSession != nil {
		req.OnSession(turn.res.SessionID)
	}
	return turn.res, turn.err
}

// fakeRepo records every call as "Method arg…", in order, and answers from its
// scripted fields. errs fails a method by name.
type fakeRepo struct {
	calls        []string
	errs         map[string]error
	refs         map[string]bool
	changedPaths []string
	commitsAhead map[string]int // ref → commits of HEAD it lacks
	diffNames    []string
}

func (f *fakeRepo) record(method string, args ...string) error {
	f.calls = append(f.calls, strings.TrimSpace(method+" "+strings.Join(args, " ")))
	return f.errs[method]
}

func (f *fakeRepo) Fetch(_ context.Context, remote string) error { return f.record("Fetch", remote) }

func (f *fakeRepo) RefExists(_ context.Context, ref string) bool {
	_ = f.record("RefExists", ref)
	return f.refs[ref]
}

func (f *fakeRepo) EnsureWorktree(_ context.Context, path, branch, remote, base string) error {
	return f.record("EnsureWorktree", path, branch, remote, base)
}

func (f *fakeRepo) RemoveWorktree(_ context.Context, path string) error {
	return f.record("RemoveWorktree", path)
}

func (f *fakeRepo) DeleteBranch(_ context.Context, branch string) error {
	return f.record("DeleteBranch", branch)
}

func (f *fakeRepo) ChangedPaths(_ context.Context, dir string) ([]string, error) {
	if err := f.record("ChangedPaths", dir); err != nil {
		return nil, err
	}
	return slices.Clone(f.changedPaths), nil
}

func (f *fakeRepo) CommitAll(_ context.Context, dir, message string) error {
	return f.record("CommitAll", dir, message)
}

func (f *fakeRepo) CommitsAhead(_ context.Context, dir, ref string) (int, error) {
	if err := f.record("CommitsAhead", dir, ref); err != nil {
		return 0, err
	}
	return f.commitsAhead[ref], nil
}

func (f *fakeRepo) DiffNames(_ context.Context, dir, rangeSpec string) ([]string, error) {
	if err := f.record("DiffNames", dir, rangeSpec); err != nil {
		return nil, err
	}
	return slices.Clone(f.diffNames), nil
}

func (f *fakeRepo) FastForward(_ context.Context, dir, ref string) error {
	return f.record("FastForward", dir, ref)
}

func (f *fakeRepo) Push(_ context.Context, dir, remote, branch string) error {
	return f.record("Push", dir, remote, branch)
}

// fakeGitHub serves scripted pull requests, reviews and comments, and records
// the pull requests it opened and the comments it posted.
type fakeGitHub struct {
	prs            map[int]domain.PullRequest // by number
	openByBranch   map[string]domain.PullRequest
	reviews        map[int][]domain.Review
	reviewComments map[int][]domain.ReviewComment
	errs           map[string]error // by method name
	created        []domain.NewPullRequest
	comments       []postedComment
	nextNumber     int
}

type postedComment struct {
	number int
	body   string
}

func (f *fakeGitHub) FindOpenPR(_ context.Context, branch string) (domain.PullRequest, bool, error) {
	if err := f.errs["FindOpenPR"]; err != nil {
		return domain.PullRequest{}, false, err
	}
	pr, ok := f.openByBranch[branch]
	return pr, ok, nil
}

func (f *fakeGitHub) CreatePR(_ context.Context, pr domain.NewPullRequest) (domain.PullRequest, error) {
	if err := f.errs["CreatePR"]; err != nil {
		return domain.PullRequest{}, err
	}
	f.created = append(f.created, pr)
	f.nextNumber++
	created := domain.PullRequest{
		Number: f.nextNumber,
		URL:    fmt.Sprintf("https://github.com/acme/my-service/pull/%d", f.nextNumber),
		State:  "open",
	}
	if f.prs == nil {
		f.prs = map[int]domain.PullRequest{}
	}
	f.prs[created.Number] = created
	return created, nil
}

func (f *fakeGitHub) GetPR(_ context.Context, number int) (domain.PullRequest, error) {
	if err := f.errs["GetPR"]; err != nil {
		return domain.PullRequest{}, err
	}
	pr, ok := f.prs[number]
	if !ok {
		return domain.PullRequest{}, errors.New("fake github: no such pull request")
	}
	return pr, nil
}

func (f *fakeGitHub) ListReviews(_ context.Context, number int) ([]domain.Review, error) {
	if err := f.errs["ListReviews"]; err != nil {
		return nil, err
	}
	return slices.Clone(f.reviews[number]), nil
}

func (f *fakeGitHub) ListReviewComments(_ context.Context, number int) ([]domain.ReviewComment, error) {
	if err := f.errs["ListReviewComments"]; err != nil {
		return nil, err
	}
	return slices.Clone(f.reviewComments[number]), nil
}

func (f *fakeGitHub) Comment(_ context.Context, number int, body string) error {
	if err := f.errs["Comment"]; err != nil {
		return err
	}
	f.comments = append(f.comments, postedComment{number, body})
	return nil
}

// fakeChecks passes or fails each Run according to its script, in order; a
// run beyond the script fails. It records the directory of each run.
type fakeChecks struct {
	passes       []bool
	runs         []string
	preflightErr error
	preflights   []string
}

func (f *fakeChecks) Run(_ context.Context, dir string, commands []domain.CheckCommand) domain.CheckReport {
	f.runs = append(f.runs, dir)
	passed := len(f.runs) <= len(f.passes) && f.passes[len(f.runs)-1]
	output := fmt.Sprintf("$ %d commands\n", len(commands))
	if !passed {
		output += "FAIL\n"
	}
	return domain.CheckReport{Passed: passed, Output: output}
}

func (f *fakeChecks) Preflight(_ context.Context, dir string, _ []string) error {
	f.preflights = append(f.preflights, dir)
	return f.preflightErr
}
