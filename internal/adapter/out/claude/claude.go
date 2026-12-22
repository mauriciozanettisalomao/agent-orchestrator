// Package claude runs Claude Code headless (`claude -p`) as the coding agent.
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/platform/childenv"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/apperrors"
	"github.com/mauriciozanettisalomao/agent-orchestrator/pkg/truncate"
)

var _ out.Coder = (*Claude)(nil)

// Claude is the coding agent. Its environment is the process environment
// without the secrets (childenv), so the agent never sees the GitHub token.
type Claude struct {
	binary       string
	model        string
	allowedTools []string
	maxBudgetUSD float64
	timeout      time.Duration
	idleTimeout  time.Duration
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

// Code sends req.Prompt to claude in req.Dir and waits for the result. When
// claude fails after starting a session, the result still carries the
// SessionID, so the caller can resume it. req.Transcript receives every
// stream-json line.
func (c *Claude) Code(ctx context.Context, req domain.CodeRequest) (domain.CodeResult, error) {
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var idle *time.Timer
	if c.idleTimeout > 0 {
		idle = time.AfterFunc(c.idleTimeout, func() { stop(errIdle) })
		defer idle.Stop()
	}
	// dontAsk: any tool not in the allowlist is denied instead of prompting.
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "dontAsk"}
	tools := c.allowedTools
	if req.AllowedTools != nil {
		tools = req.AllowedTools
	}
	if len(tools) > 0 {
		args = append(args, "--allowedTools", strings.Join(tools, ","))
	}
	if c.model != "" {
		args = append(args, "--model", c.model)
	}
	if c.maxBudgetUSD > 0 {
		args = append(args, "--max-budget-usd", fmt.Sprintf("%.2f", c.maxBudgetUSD))
	}
	if req.ResumeSession != "" {
		args = append(args, "--resume", req.ResumeSession)
	}

	bin := c.binary
	if bin == "" {
		bin = "claude"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = req.Dir
	cmd.Env = childenv.Environ()
	cmd.Stdin = strings.NewReader(req.Prompt) // long prompts stay out of argv
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return domain.CodeResult{}, err
	}
	if err := cmd.Start(); err != nil {
		return domain.CodeResult{}, fmt.Errorf("start claude: %w", err)
	}
	// Once stopped (idle, timeout or interrupt), unblock the read loop even if a
	// child of claude still holds its stdout open.
	context.AfterFunc(ctx, func() { stdout.Close() })

	var res domain.CodeResult
	var final *event
	reader := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, readErr := reader.ReadBytes('\n')
		if idle != nil {
			idle.Reset(c.idleTimeout)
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
			return res, fmt.Errorf("claude wrote nothing for %s and was stopped (likely hung)", c.idleTimeout)
		}
		if ctx.Err() != nil {
			return res, fmt.Errorf("claude: %w", ctx.Err())
		}
		return res, fmt.Errorf("claude exited (%v) without a result: %s", waitErr, truncate.Tail(stderr.String(), 2000))
	}
	res.Text = strings.TrimSpace(final.Result)
	res.CostUSD = final.TotalCostUSD
	res.Turns = final.NumTurns
	res.Subtype = final.Subtype
	for _, d := range final.PermissionDenials {
		res.DeniedTools = append(res.DeniedTools, d.ToolName)
	}
	if final.IsError && isUsageLimit(final.APIErrorStatus, final.Result) {
		return res, &apperrors.UsageLimitError{Message: strings.TrimSpace(final.Result)}
	}
	if waitErr != nil || final.IsError {
		return res, fmt.Errorf("claude finished with %q (exit: %v): %s", final.Subtype, waitErr, truncate.Tail(final.Result, 2000))
	}
	return res, nil
}

var errIdle = errors.New("claude idle")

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

// Option configures a Claude.
type Option func(*Claude)

// WithBinary sets the claude executable; empty means "claude" on PATH.
func WithBinary(binary string) Option { return func(c *Claude) { c.binary = binary } }

// WithModel sets --model; empty leaves claude's default.
func WithModel(model string) Option { return func(c *Claude) { c.model = model } }

// WithAllowedTools sets the default tool allowlist; anything else is denied.
// A request's own AllowedTools, when not nil, replaces it for that turn.
func WithAllowedTools(tools []string) Option {
	return func(c *Claude) { c.allowedTools = tools }
}

// WithMaxBudgetUSD caps the cost of one turn; 0 means no cap.
func WithMaxBudgetUSD(usd float64) Option { return func(c *Claude) { c.maxBudgetUSD = usd } }

// WithTimeout stops a turn after d; 0 means no limit.
func WithTimeout(d time.Duration) Option { return func(c *Claude) { c.timeout = d } }

// WithIdleTimeout stops claude when it writes no event for d, so a hung CLI
// costs minutes instead of the whole timeout. Keep it above the longest
// silent tool call (a Bash command runs for at most 10 minutes). 0 disables it.
func WithIdleTimeout(d time.Duration) Option { return func(c *Claude) { c.idleTimeout = d } }

// New returns the coding agent.
func New(opts ...Option) *Claude {
	c := &Claude{}
	for _, opt := range opts {
		opt(c)
	}
	return c
}
