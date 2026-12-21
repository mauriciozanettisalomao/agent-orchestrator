package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

func TestPreflight(t *testing.T) {
	ok := domain.Config{Preflight: []string{"true", "echo ready"}}
	if err := preflight(context.Background(), t.TempDir(), ok); err != nil {
		t.Fatalf("passing preflight: %v", err)
	}
	bad := domain.Config{Preflight: []string{"true", "echo 'daemon not running' >&2; exit 1", "touch never-runs"}}
	err := preflight(context.Background(), t.TempDir(), bad)
	if err == nil || !strings.Contains(err.Error(), "nothing was done") || !strings.Contains(err.Error(), "daemon not running") {
		t.Fatalf("err = %v", err)
	}
}
