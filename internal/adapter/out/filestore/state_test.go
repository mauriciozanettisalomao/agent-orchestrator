package filestore

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

// stateFixture is state.json as the code before the domain types wrote it:
// every field of one task, only the required ones of another.
const stateFixture = `{
  "version": 1,
  "tasks": {
    "0.1": {
      "id": "0.1",
      "status": "merged",
      "branch": "slice/0.1-domain",
      "pr_number": 12,
      "pr_url": "https://github.com/acme/app/pull/12",
      "attempts": 2,
      "session_id": "s-1",
      "agent_reply": "## Summary\n\"quoted\" · done",
      "cost_usd": 3.25,
      "handled_review_ids": [
        1,
        2
      ],
      "pending_review_ids": [
        3
      ],
      "last_error": "boom",
      "updated_at": "2026-12-20T10:11:12.123456789-03:00"
    },
    "0.2": {
      "id": "0.2",
      "status": "pending",
      "updated_at": "0001-01-01T00:00:00Z"
    }
  }
}`

func TestStateRoundTripIsByteIdentical(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".orchestrator"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".orchestrator", "state.json")
	if err := os.WriteFile(path, []byte(stateFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStateStore(root)
	states, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := &domain.State{
		ID: "0.1", Status: domain.StatusMerged, Branch: "slice/0.1-domain", PRNumber: 12,
		PRURL: "https://github.com/acme/app/pull/12", Attempts: 2, SessionID: "s-1",
		AgentReply: "## Summary\n\"quoted\" · done", CostUSD: 3.25,
		HandledReviewIDs: []int64{1, 2}, PendingReviewIDs: []int64{3}, LastError: "boom",
		UpdatedAt: time.Date(2026, 12, 20, 10, 11, 12, 123456789, time.FixedZone("", -3*3600)),
	}
	got := states["0.1"]
	if got == nil || !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Fatalf("0.1 = %+v", got)
	}
	got.UpdatedAt = want.UpdatedAt
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("0.1 = %+v, want %+v", got, want)
	}
	if st := states["0.2"]; st == nil || st.Status != domain.StatusPending {
		t.Fatalf("0.2 = %+v", st)
	}

	states, err = store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(states); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != stateFixture {
		i := 0
		for i < len(got) && i < len(stateFixture) && got[i] == stateFixture[i] {
			i++
		}
		t.Fatalf("saved state differs from the fixture at byte %d: got %q, want %q", i, tail(got, i), tail(stateFixture, i))
	}
	// The temp file was renamed, not left behind.
	entries, err := os.ReadDir(filepath.Join(root, ".orchestrator"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("files after save: %v", entries)
	}
}

func tail(s string, from int) string {
	if from+40 < len(s) {
		return s[from : from+40]
	}
	return s[from:]
}

func TestLoadMissingState(t *testing.T) {
	states, err := NewStateStore(t.TempDir()).Load()
	if err != nil || states == nil || len(states) != 0 {
		t.Fatalf("states = %v, err = %v", states, err)
	}
}
