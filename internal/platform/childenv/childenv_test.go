package childenv

import (
	"slices"
	"testing"
)

func TestFilter(t *testing.T) {
	env := []string{
		"PATH=/usr/bin",
		"ORCHESTRATOR_GITHUB_TOKEN=a",
		"GITHUB_TOKEN=b",
		"GH_TOKEN=c",
		"GITHUB_PAT=d",
		"SSH_AUTH_SOCK=/tmp/agent",
		"SSH_AGENT_PID=42",
		"HOME=/home/me",
		"MY_GITHUB_TOKEN_NOTE=kept: only exact names are secret",
	}
	want := []string{"PATH=/usr/bin", "HOME=/home/me", "MY_GITHUB_TOKEN_NOTE=kept: only exact names are secret"}
	if got := Filter(env); !slices.Equal(got, want) {
		t.Fatalf("Filter = %q, want %q", got, want)
	}
}

func TestEnvironDropsSecrets(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "secret")
	t.Setenv("CHILDENV_TEST_KEEP", "yes")
	env := Environ()
	if slices.Contains(env, "GITHUB_TOKEN=secret") {
		t.Fatal("GITHUB_TOKEN reached the child environment")
	}
	if !slices.Contains(env, "CHILDENV_TEST_KEEP=yes") {
		t.Fatal("an ordinary variable was dropped")
	}
}
