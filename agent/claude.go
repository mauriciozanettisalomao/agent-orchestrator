// Package agent runs Claude Code headless (`claude -p`) as the coding agent.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type Claude struct {
	Binary       string
	Model        string
	AllowedTools []string
	MaxBudgetUSD float64
	Timeout      time.Duration
	// IdleTimeout stops claude when it writes no event for this long, so a
	// hung CLI costs minutes instead of the whole Timeout. Keep it above the
	// longest silent tool call (a Bash command runs for at most 10 minutes).
	IdleTimeout time.Duration
	// Env is the whole environment of the claude process. Callers remove
	// secrets (such as the GitHub token) before setting it.
	Env []string
}

type Request struct {
	Dir    string
	Prompt string
	// ResumeSession, when set, continues that conversation, so the agent
	// keeps the context of its earlier attempt.
	ResumeSession string
	// Transcript, when set, receives every stream-json event as it arrives,
	// so a long run can be followed with tail -f.
	Transcript io.Writer
	// OnToolUse, when set, is called for every tool call the agent makes.
	OnToolUse func(tool, detail string)
	// OnSession, when set, is called as soon as the session ID is known (the
	// first event), so the caller can persist it before the run ends.
	OnSession func(id string)
}

type Result struct {
	Text      string
	SessionID string
	CostUSD   float64
	Turns     int
	Subtype   string
	// DeniedTools names the tools the agent tried outside its allowlist. A
	// recurring entry means the allowlist is too tight, or the agent is wandering.
	DeniedTools []string
}

// event is one stream-json line. Only the fields used here are decoded.
type event struct {
	Type    string `json:"type"`
	Message struct {
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	} `json:"message"`
	// Set on the final "result" event.
	Subtype           string  `json:"subtype"`
	IsError           bool    `json:"is_error"`
	APIErrorStatus    int     `json:"api_error_status"`
	Result            string  `json:"result"`
	SessionID         string  `json:"session_id"`
	TotalCostUSD      float64 `json:"total_cost_usd"`
	NumTurns          int     `json:"num_turns"`
	PermissionDenials []struct {
		ToolName string `json:"tool_name"`
	} `json:"permission_denials"`
}

// Run sends req.Prompt to claude in req.Dir and waits for the result. When
// claude fails after starting a session, the Result still carries the
// SessionID, so the caller can resume it.
func (c Claude) Run(ctx context.Context, req Request) (Result, error) {
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var idle *time.Timer
	if c.IdleTimeout > 0 {
		idle = time.AfterFunc(c.IdleTimeout, func() { stop(errIdle) })
		defer idle.Stop()
	}
	// dontAsk: any tool not in the allowlist is denied instead of prompting.
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "dontAsk"}
	if len(c.AllowedTools) > 0 {
		args = append(args, "--allowedTools", strings.Join(c.AllowedTools, ","))
	}
	if c.Model != "" {
		args = append(args, "--model", c.Model)
	}
	if c.MaxBudgetUSD > 0 {
		args = append(args, "--max-budget-usd", fmt.Sprintf("%.2f", c.MaxBudgetUSD))
	}
	if req.ResumeSession != "" {
		args = append(args, "--resume", req.ResumeSession)
	}

	bin := c.Binary
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = req.Dir
	cmd.Env = c.Env
	cmd.Stdin = strings.NewReader(req.Prompt) // long prompts stay out of argv
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("start claude: %w", err)
	}
	// Once stopped (idle, timeout or interrupt), unblock the read loop even if a
	// child of claude still holds its stdout open.
	context.AfterFunc(ctx, func() { stdout.Close() })

	var res Result
	var final *event
	reader := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, readErr := reader.ReadBytes('\n')
		if idle != nil {
			idle.Reset(c.IdleTimeout)
		}
		if len(bytes.TrimSpace(line)) > 0 {
			if req.Transcript != nil {
				req.Transcript.Write(line)
			}
			var ev event
			if json.Unmarshal(line, &ev) == nil {
				// Known from the first event, and kept if claude dies later.
				if ev.SessionID != "" && ev.SessionID != res.SessionID {
					res.SessionID = ev.SessionID
					if req.OnSession != nil {
						req.OnSession(ev.SessionID)
					}
				}
				switch ev.Type {
				case "assistant":
					for _, part := range ev.Message.Content {
						if part.Type == "tool_use" && req.OnToolUse != nil {
							req.OnToolUse(part.Name, toolDetail(part.Input))
						}
					}
				case "result":
					final = &ev
				}
			}
		}
		if readErr != nil {
			break // io.EOF when claude exits
		}
	}
	waitErr := cmd.Wait()

	if final == nil {
		if errors.Is(context.Cause(ctx), errIdle) {
			return res, fmt.Errorf("claude wrote nothing for %s and was stopped (likely hung)", c.IdleTimeout)
		}
		if ctx.Err() != nil {
			return res, fmt.Errorf("claude: %w", ctx.Err())
		}
		return res, fmt.Errorf("claude exited (%v) without a result: %s", waitErr, tail(stderr.String(), 2000))
	}
	res.Text = strings.TrimSpace(final.Result)
	res.CostUSD = final.TotalCostUSD
	res.Turns = final.NumTurns
	res.Subtype = final.Subtype
	for _, d := range final.PermissionDenials {
		res.DeniedTools = append(res.DeniedTools, d.ToolName)
	}
	if final.IsError && isUsageLimit(final.APIErrorStatus, final.Result) {
		return res, &UsageLimitError{Message: strings.TrimSpace(final.Result)}
	}
	if waitErr != nil || final.IsError {
		return res, fmt.Errorf("claude finished with %q (exit: %v): %s", final.Subtype, waitErr, tail(final.Result, 2000))
	}
	return res, nil
}

var errIdle = errors.New("claude idle")

// UsageLimitError means the account's usage limit is reached. Retrying before
// it resets fails the same way, so callers should stop instead of retrying.
type UsageLimitError struct {
	Message string // claude's own text, which says when the limit resets
}

func (e *UsageLimitError) Error() string {
	return "claude usage limit reached: " + e.Message
}

// isUsageLimit recognizes claude's usage-limit result: an API 429, or its
// text, e.g. "You've hit your limit · resets 11:50pm (America/Sao_Paulo)" or
// "You've hit your 5-hour limit · resets 11:10pm (America/Sao_Paulo)".
func isUsageLimit(apiStatus int, result string) bool {
	if apiStatus == 429 {
		return true
	}
	return usageLimitText.MatchString(result)
}

var usageLimitText = regexp.MustCompile(`(?i)hit your (\S+ )?limit|usage limit`)

// toolDetail picks the one input field that says what a tool call does.
func toolDetail(input json.RawMessage) string {
	var fields map[string]any
	if json.Unmarshal(input, &fields) != nil {
		return ""
	}
	for _, key := range []string{"command", "file_path", "pattern", "path", "skill", "url"} {
		if v, ok := fields[key].(string); ok && v != "" {
			v = strings.ReplaceAll(v, "\n", " ")
			if len(v) > 160 {
				v = v[:160] + "…"
			}
			return v
		}
	}
	return ""
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
