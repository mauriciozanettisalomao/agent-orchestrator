package claude

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
)

// fakeClaude writes a script that prints the given stream-json lines and exits with code.
func fakeClaude(t *testing.T, code int, lines ...string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\ncat > /dev/null\n" // consume the prompt
	for _, l := range lines {
		quoted := "'" + strings.ReplaceAll(l, "'", `'\''`) + "'"
		script += "printf '%s\\n' " + quoted + "\n"
	}
	script += "exit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

const (
	initEvent = `{"type":"system","subtype":"init","session_id":"s-1"}`
	toolEvent = `{"type":"assistant","session_id":"s-1","message":{"content":[{"type":"text","text":"hi"},{"type":"tool_use","name":"Bash","input":{"command":"go test ./..."}}]}}`
)

func TestRunSuccess(t *testing.T) {
	bin := fakeClaude(t, 0, initEvent, toolEvent,
		`{"type":"result","subtype":"success","is_error":false,"result":" PR body ","session_id":"s-1","total_cost_usd":0.5,"num_turns":3,"permission_denials":[{"tool_name":"WebFetch"}]}`)
	var transcript bytes.Buffer
	var tools, sessions []string
	res, err := New(WithBinary(bin)).Code(context.Background(), domain.CodeRequest{
		Dir: t.TempDir(), Prompt: "do it", Transcript: &transcript,
		OnToolUse: func(tool, detail string) { tools = append(tools, tool+": "+detail) },
		OnSession: func(id string) { sessions = append(sessions, id) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sessions, []string{"s-1"}) { // three events carry it; reported once
		t.Fatalf("sessions = %v", sessions)
	}
	if res.Text != "PR body" || res.SessionID != "s-1" || res.CostUSD != 0.5 || res.Turns != 3 {
		t.Fatalf("result = %+v", res)
	}
	if !slices.Equal(res.DeniedTools, []string{"WebFetch"}) {
		t.Fatalf("denied = %v", res.DeniedTools)
	}
	if !slices.Equal(tools, []string{"Bash: go test ./..."}) {
		t.Fatalf("tools = %v", tools)
	}
	if strings.Count(transcript.String(), "\n") != 3 {
		t.Fatalf("transcript has %d lines, want 3", strings.Count(transcript.String(), "\n"))
	}
}

func TestRunErrorKeepsSession(t *testing.T) {
	bin := fakeClaude(t, 1, initEvent,
		`{"type":"result","subtype":"success","is_error":true,"result":"API Error: socket closed","session_id":"s-1"}`)
	res, err := New(WithBinary(bin)).Code(context.Background(), domain.CodeRequest{Dir: t.TempDir(), Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "socket closed") {
		t.Fatalf("err = %v", err)
	}
	if res.SessionID != "s-1" {
		t.Fatalf("session lost: %+v", res)
	}
}

func TestRunDiesWithoutResult(t *testing.T) {
	bin := fakeClaude(t, 2, initEvent)
	res, err := New(WithBinary(bin)).Code(context.Background(), domain.CodeRequest{Dir: t.TempDir(), Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "without a result") {
		t.Fatalf("err = %v", err)
	}
	if res.SessionID != "s-1" {
		t.Fatalf("session lost: %+v", res)
	}
}

func TestRunUsageLimit(t *testing.T) {
	bin := fakeClaude(t, 1, initEvent,
		`{"type":"result","subtype":"success","is_error":true,"result":"You've hit your limit · resets 11:50pm (America/Sao_Paulo)","session_id":"s-1"}`)
	res, err := New(WithBinary(bin)).Code(context.Background(), domain.CodeRequest{Dir: t.TempDir(), Prompt: "x"})
	var limit *apperrors.UsageLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("err = %v, want *UsageLimitError", err)
	}
	if !strings.Contains(limit.Message, "resets 11:50pm") {
		t.Fatalf("message lost: %q", limit.Message)
	}
	if want := "claude usage limit reached: You've hit your limit · resets 11:50pm (America/Sao_Paulo)"; err.Error() != want {
		t.Fatalf("text = %q, want %q", err.Error(), want)
	}
	if res.SessionID != "s-1" {
		t.Fatalf("session lost: %+v", res)
	}
}

func TestRunOtherErrorIsNotUsageLimit(t *testing.T) {
	bin := fakeClaude(t, 1, initEvent,
		`{"type":"result","subtype":"success","is_error":true,"result":"API Error: socket closed","session_id":"s-1"}`)
	_, err := New(WithBinary(bin)).Code(context.Background(), domain.CodeRequest{Dir: t.TempDir(), Prompt: "x"})
	var limit *apperrors.UsageLimitError
	if err == nil || errors.As(err, &limit) {
		t.Fatalf("err = %v, want a plain error", err)
	}
}

func TestRunStopsWhenIdle(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\ncat > /dev/null\nprintf '%s\\n' '" + initEvent + "'\nexec sleep 30\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	// The timeout leaves room for a slow process start before the first event.
	res, err := New(WithBinary(bin), WithIdleTimeout(2*time.Second)).Code(context.Background(), domain.CodeRequest{Dir: t.TempDir(), Prompt: "x"})
	if err == nil || !strings.Contains(err.Error(), "wrote nothing") {
		t.Fatalf("err = %v, want an idle error", err)
	}
	if res.SessionID != "s-1" {
		t.Fatalf("session lost: %+v", res)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s to stop an idle claude", took)
	}
}

func TestRunActiveIsNotIdle(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\ncat > /dev/null\n"
	// An event every 500ms for 4s: twice the timeout in all, never 2s of silence.
	for i := 0; i < 8; i++ {
		script += "printf '%s\\n' '" + initEvent + "'\nsleep 0.5\n"
	}
	script += "printf '%s\\n' '" + `{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-1"}` + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := New(WithBinary(bin), WithIdleTimeout(2*time.Second)).Code(context.Background(), domain.CodeRequest{Dir: t.TempDir(), Prompt: "x"})
	if err != nil || res.Text != "done" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

// A request's AllowedTools replaces the default allowlist for that turn; a
// nil one keeps the default.
func TestRunAllowedToolsPerRequest(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat > /dev/null\necho \"$@\" > '" + argsFile + "'\n" +
		"printf '%s\\n' '" + `{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-1"}` + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	agent := New(WithBinary(bin), WithAllowedTools([]string{"Read", "Bash(go test:*)"}))
	for _, tt := range []struct {
		tools []string
		want  string
	}{
		{nil, "--allowedTools Read,Bash(go test:*)"},
		{[]string{"Read", "Write(./.orchestrator/**)"}, "--allowedTools Read,Write(./.orchestrator/**)"},
	} {
		if _, err := agent.Code(context.Background(), domain.CodeRequest{Dir: dir, Prompt: "x", AllowedTools: tt.tools}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), tt.want) {
			t.Errorf("tools %q: args = %q, want %q", tt.tools, data, tt.want)
		}
	}
}

// The agent process gets the environment without the secrets (§9 "Secrets").
func TestRunFiltersSecretsFromEnv(t *testing.T) {
	for _, key := range []string{"ORCHESTRATOR_GITHUB_TOKEN", "GITHUB_TOKEN", "GH_TOKEN", "SSH_AUTH_SOCK"} {
		t.Setenv(key, "secret-"+key)
	}
	t.Setenv("CLAUDE_TEST_KEEP", "kept")
	dir := t.TempDir()
	envFile := filepath.Join(dir, "env.txt")
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat > /dev/null\nenv > '" + envFile + "'\n" +
		"printf '%s\\n' '" + `{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s-1"}` + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(WithBinary(bin)).Code(context.Background(), domain.CodeRequest{Dir: dir, Prompt: "x"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	env := string(data)
	for _, key := range []string{"ORCHESTRATOR_GITHUB_TOKEN", "GITHUB_TOKEN", "GH_TOKEN", "SSH_AUTH_SOCK"} {
		if strings.Contains(env, key+"=") || strings.Contains(env, "secret-"+key) {
			t.Errorf("%s reached the agent's environment", key)
		}
	}
	if !strings.Contains(env, "CLAUDE_TEST_KEEP=kept") {
		t.Error("an ordinary variable was dropped from the agent's environment")
	}
}

func TestIsUsageLimit(t *testing.T) {
	for _, tc := range []struct {
		status int
		text   string
		want   bool
	}{
		{0, "You've hit your limit · resets 11:50pm (America/Sao_Paulo)", true},
		{0, "You've hit your 5-hour limit · resets 11:10pm (America/Sao_Paulo)", true},
		{0, "You've hit your weekly limit · resets Mon", true},
		{429, "anything", true},
		{0, "API Error: socket closed", false},
		{500, "API Error: overloaded", false},
	} {
		if got := isUsageLimit(tc.status, tc.text); got != tc.want {
			t.Errorf("isUsageLimit(%d, %q) = %v, want %v", tc.status, tc.text, got, tc.want)
		}
	}
}
