// Package childenv builds the environment of the child processes that run
// code the orchestrator does not control: the coding agent and the checks.
package childenv

import (
	"os"
	"strings"
)

// secretEnv never reaches the agent or the checks: the agent has no business
// with GitHub, and code it writes runs during the checks. That includes the
// SSH agent socket, which would let that code push with your key.
var secretEnv = map[string]bool{
	"ORCHESTRATOR_GITHUB_TOKEN": true,
	"GITHUB_TOKEN":              true,
	"GH_TOKEN":                  true,
	"GITHUB_PAT":                true,
	"SSH_AUTH_SOCK":             true,
	"SSH_AGENT_PID":             true,
}

// Filter returns env without the secret variables, keeping the order.
func Filter(env []string) []string {
	var kept []string
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if !secretEnv[key] {
			kept = append(kept, kv)
		}
	}
	return kept
}

// Environ is the process environment without the secret variables.
func Environ() []string {
	return Filter(os.Environ())
}
