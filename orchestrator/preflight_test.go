package orchestrator

import (
	"context"
	"strings"
	"testing"
)

func TestPreflight(t *testing.T) {
	ok := Config{Preflight: []string{"true", "echo ready"}}
	if err := preflight(context.Background(), t.TempDir(), ok); err != nil {
		t.Fatalf("passing preflight: %v", err)
	}
	bad := Config{Preflight: []string{"true", "echo 'daemon not running' >&2; exit 1", "touch never-runs"}}
	err := preflight(context.Background(), t.TempDir(), bad)
	if err == nil || !strings.Contains(err.Error(), "nothing was done") || !strings.Contains(err.Error(), "daemon not running") {
		t.Fatalf("err = %v", err)
	}
}
