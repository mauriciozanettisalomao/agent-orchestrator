package checkrun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

func TestPreflight(t *testing.T) {
	r := New()
	if err := r.Preflight(context.Background(), t.TempDir(), []string{"true", "echo ready"}); err != nil {
		t.Fatalf("passing preflight: %v", err)
	}
	dir := t.TempDir()
	err := r.Preflight(context.Background(), dir, []string{"true", "echo 'daemon not running' >&2; exit 1", "touch never-runs"})
	if err == nil || !strings.Contains(err.Error(), "nothing was done") || !strings.Contains(err.Error(), "daemon not running") {
		t.Fatalf("err = %v", err)
	}
	want := "environment not ready, nothing was done: preflight \"echo 'daemon not running' >&2; exit 1\" failed: exit status 1\ndaemon not running\n"
	if err.Error() != want {
		t.Fatalf("text = %q, want %q", err.Error(), want)
	}
	if _, err := os.Stat(filepath.Join(dir, "never-runs")); err == nil {
		t.Fatal("preflight went on after a failure")
	}
}

// passingChecksLog and failingChecksLog are checks logs as the code before
// the adapters wrote them.
const (
	passingChecksLog = "$ echo hello\nhello\n\n$ printf 'no newline'\nno newline\n"
	failingChecksLog = "$ echo first\nfirst\n\n$ echo out; echo err >&2; exit 3\nout\nerr\n\nFAILED (lint): exit status 3\n"
)

func TestRunReportFormat(t *testing.T) {
	r := New(WithTimeout(time.Minute))
	ctx := context.Background()

	rep := r.Run(ctx, t.TempDir(), []domain.CheckCommand{
		{Check: "go", Command: "echo hello"},
		{Check: "go", Command: "printf 'no newline'"},
	})
	if !rep.Passed || rep.Output != passingChecksLog {
		t.Fatalf("passing: passed=%v output=%q, want %q", rep.Passed, rep.Output, passingChecksLog)
	}

	dir := t.TempDir()
	rep = r.Run(ctx, dir, []domain.CheckCommand{
		{Check: "go", Command: "echo first"},
		{Check: "lint", Command: "echo out; echo err >&2; exit 3"},
		{Check: "lint", Command: "touch never-runs"},
	})
	if rep.Passed || rep.Output != failingChecksLog {
		t.Fatalf("failing: passed=%v output=%q, want %q", rep.Passed, rep.Output, failingChecksLog)
	}
	if _, err := os.Stat(filepath.Join(dir, "never-runs")); err == nil {
		t.Fatal("checks went on after a failure")
	}
}

func TestRunTimeout(t *testing.T) {
	rep := New(WithTimeout(200*time.Millisecond)).Run(context.Background(), t.TempDir(), []domain.CheckCommand{
		{Check: "slow", Command: "exec sleep 5"},
	})
	if rep.Passed || !strings.Contains(rep.Output, "FAILED (slow): signal: killed") {
		t.Fatalf("passed=%v output=%q", rep.Passed, rep.Output)
	}
}

// Code the agent wrote runs during the checks: it must not see the GitHub
// token nor the SSH agent (§9 "Secrets").
func TestRunFiltersSecretsFromEnv(t *testing.T) {
	secrets := []string{"ORCHESTRATOR_GITHUB_TOKEN", "GITHUB_TOKEN", "GH_TOKEN", "SSH_AUTH_SOCK"}
	for _, key := range secrets {
		t.Setenv(key, "secret-"+key)
	}
	t.Setenv("CHECKRUN_TEST_KEEP", "kept")
	rep := New(WithTimeout(time.Minute)).Run(context.Background(), t.TempDir(), []domain.CheckCommand{{Check: "env", Command: "env"}})
	if !rep.Passed {
		t.Fatalf("env failed: %s", rep.Output)
	}
	for _, key := range secrets {
		if strings.Contains(rep.Output, key+"=") || strings.Contains(rep.Output, "secret-"+key) {
			t.Errorf("%s reached the check's environment", key)
		}
	}
	if !strings.Contains(rep.Output, "CHECKRUN_TEST_KEEP=kept") {
		t.Error("an ordinary variable was dropped from the check's environment")
	}
}
