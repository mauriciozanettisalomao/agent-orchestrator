# SDD: agent-orchestrator web UI

| Field | Value |
|---|---|
| Status | Draft |
| Name | `agent-orchestrator` (renamed from `go-agent-orchestrator`; the binary is still `orchestrator`) |
| Author | Mauricio Zanetti Salomao |
| Date | 2026-12-20 |
| Built by | the orchestrator itself: `split` reads this document, `run` implements §10 one slice at a time |

## 1. Purpose

The orchestrator runs from the terminal today. To learn what it is doing you read `status`, `state.json` and
the JSONL transcripts under `.orchestrator/logs/`. To act on it you type `run`, `retry <id>` or
`reset <id>`.

This project adds **`orchestrator ui`**, a local web UI for one target repository. In it you can:

1. Read the **design document** (the SDD) and the **split** (split notes, `plan.json`, one spec per slice),
   with the markdown rendered.
2. See **where every slice is**: its status, dependencies, pull request, cost, and for the slice in progress,
   **the current step** (agent attempt *n* of *max*, checks, publishing).
3. Read the **logs**: agent transcripts as a readable timeline, check output, and each command's own log,
   followed live while a command runs.
4. **Act**: `run`, `retry`, `reset`, `split -force`, cancel a running command.
5. **See your Claude usage**: the 5-hour and 7-day windows (utilization and reset time), the last time a run
   hit the limit, the spend per slice. A **Check now** button gets fresh numbers.

### 1.1 Goals

- One command, one binary: `orchestrator ui -repo ../my-service`, opened in the browser.
- **The CLI stays the only writer.** The UI never writes `state.json`, `plan.json` or the worktrees. Every
  action runs the orchestrator's own subcommand as a child process. The existing lock, state machine and
  crash safety keep working unchanged, and a run started from cron shows up in the UI like one started from
  the UI.
- No frontend build step: server-rendered `html/template`, a little vanilla JS, embedded with `embed`.
- Safe on a developer machine: loopback only, a session token, no raw HTML from markdown (§8).

### 1.2 Non-goals

- Hosting the UI for a team, or exposing it beyond `127.0.0.1`.
- Editing the plan, specs or config in the browser. You edit them in your editor and commit them, as today.
- Several repositories in one UI process. Run one `orchestrator ui` per repository, each on its own port.
- A scheduler ("keep running every 10 minutes"). Cron does that today; see §12.
- Rendering Mermaid diagrams in v1. They show as code blocks (Q2).

## 2. What exists today

The repository has Go packages, and the only dependency is the standard library:

| Package | Role |
|---|---|
| `cmd/orchestrator` | flag parsing; one `switch` case per command (`init`, `split`, `run`, `status`, `retry`, `reset`) |
| `orchestrator` | the use cases: `Init`, `Split`, `Run`, `Status`, `Retry`, `Reset`; `Workspace` (paths under `.orchestrator/`), `Config` |
| `task` | `Spec` (one slice from `plan.json`), `State` (progress, in `state.json`), the status state machine, `Plan.Next`, `Plan.WaitingOn` |
| `store` | `Load`/`Save` of `state.json` (atomic: temp file + rename), `Lock` (non-blocking `flock` on `run.lock`) |
| `agent` | runs `claude -p --output-format stream-json`, parses events, idle timeout, `UsageLimitError` |
| `git`, `github` | `git` as a program; GitHub REST |

Files in the target repository (`.orchestrator/`):

| File | Written by | Content |
|---|---|---|
| `config.json` | human | checks, reviewers, agent settings |
| `split-notes.md` | human | guidance for `split` |
| `plan.json`, `specs/<id>.md` | `split`, then human | the slices |
| `state.json` | orchestrator | `{"version":1,"tasks":{"<id>":State}}` |
| `logs/<ts>-<id>-<phase>-<attempt>-agent.jsonl` | `run` | the agent's stream-json transcript |
| `logs/<ts>-<id>-<phase>-<attempt>-checks.log` | `run` | `$ <cmd>` followed by its output, for each check command |
| `logs/<ts>-split.jsonl` | `split` | the planner's transcript |
| `run.lock` | every command that changes state | empty; only the `flock` matters |
| `worktrees/<id>/` | `run` | one git worktree per slice |

`<ts>` is UTC, `20060102T150405Z`. `<phase>` is `implement` or `revise`.

Today the UI would be missing three things:

1. **Which step is running.** `State` has `status` and `attempts`. Whether the agent or the checks are
   running is only visible in the slog lines on the terminal, and those are not saved.
2. **The command's own log.** `slog` goes to stderr only. A cron run leaves no trace of its decisions
   (for example "waiting for review" or "nothing is ready").
3. **Usage.** The stream already carries the account's rate-limit windows (§7), but the orchestrator ignores
   them. When the limit is hit, the reset time is printed and then lost.

Slices 1.1 and 1.2 add these three things to the CLI. The UI slices only read them.

## 3. Architecture

```mermaid
flowchart LR
  browser[Browser] -- "HTTP + SSE, 127.0.0.1" --> ui
  subgraph proc_ui["orchestrator ui (long-running)"]
    ui[ui: handlers, templates, markdown] --> dash[dashboard: read model]
    ui --> jobs[ui: job runner]
  end
  dash -- reads --> files[(".orchestrator/: config, plan, specs, state, logs, usage.json, run.lock")]
  dash -- reads --> sdd[(design document)]
  jobs -- "exec: orchestrator run / retry / reset / split / usage" --> cli
  subgraph proc_cli["orchestrator <command> (child process)"]
    cli[orchestrator package] --> agent[agent: claude -p]
  end
  cli -- "writes (lock held)" --> files
  cron[cron] -. "exec: orchestrator run" .-> cli
```

New packages:

| Package | Role | Imports |
|---|---|---|
| `dashboard` | **Read model.** Loads a `Snapshot` of the workspace; indexes the logs; parses a transcript into `Event`s; reads `usage.json` and who holds the lock. No HTTP, no HTML. | stdlib, `task`, `store`, `orchestrator` (for `Workspace`, `Config`) |
| `ui` | HTTP server, security middleware, `html/template` pages, markdown rendering, the job runner, SSE | stdlib, `dashboard`, `github.com/yuin/goldmark` |

Rules:

- `dashboard` never writes. It reads files that the CLI replaces atomically (`state.json`, `usage.json`) or
  appends to (logs). A JSONL line that is only half written is skipped, and picked up on the next read.
- `ui` reaches the workspace only through `dashboard` (to read) and the job runner (to act).
- The only new third-party dependency is goldmark, and only `ui` imports it (§9, alternatives).

## 4. Changes to the CLI (what the UI needs)

### 4.1 The current step (`task.State`)

New fields, written by `run` each time the step changes and saved right away:

```go
// Step is what the run is doing for this slice right now. It is empty when no run is working on it.
Step          Step      `json:"step,omitempty"`            // "agent" | "checks" | "publishing"
StepStartedAt time.Time `json:"step_started_at,omitempty"`
```

| When | Step |
|---|---|
| before each agent attempt (implement or revise) | `agent` |
| before running the checks | `checks` |
| after the checks pass, before commit/push/PR or review reply | `publishing` |
| on `pr_open`, `needs_human`, `merged`, or when the run returns | cleared |

The phase comes from the status (`implementing` means implement, `revising` means revise). The attempt is
`Attempts`, out of `max_attempts`. A run killed with `SIGKILL` can leave a step set. The UI knows that
because nobody holds the lock (§4.2), and shows "stopped during <step>".

### 4.2 Who holds the lock (`run.lock`)

After `store.Lock` takes the `flock`, it writes one JSON line to the lock file. On unlock it truncates the
file:

```json
{"pid": 4242, "command": "run", "args": ["-repo", "."], "started_at": "2026-12-20T19:19:53Z"}
```

`store.Holder(path) (Holder, held bool, err error)` tries the lock without blocking:

- If it gets the lock, nobody holds it: it releases the lock right away and returns `held=false`.
- If it does not, it parses the line and returns it with `held=true`.

The content alone never decides whether the lock is held, because a crash leaves stale content behind.

Trade-off: while `Holder` holds the lock for those microseconds, a cron `run` that starts at that exact
moment fails with "another orchestrator run holds …" and runs again on the next tick. That is acceptable.
The alternative, checking the PID with `kill(pid, 0)`, is fooled when the PID is reused.

### 4.3 The command log

Every command that takes the lock (`run`, `split`, `retry`, `reset`, `usage`) also writes its slog output, in
the same text format, to `logs/<ts>-<command>.log`. For `retry` and `reset` the slice id goes in the name:
`logs/<ts>-retry-<id>.log`. The file has mode `0600`, like the other logs. If the file cannot be created, the
command still runs, as for transcripts today.

`main.go` builds the logger with a `slog` handler that writes to both stderr and the file (a small fan-out
handler, or `io.MultiWriter` under one `TextHandler`).

### 4.4 Usage (`.orchestrator/usage.json`)

See §7. `usage.json` joins the gitignored list in `admin.go`, and `ensureGitignore` adds it to existing
repositories on the next `init`. Because `init` refuses an existing config, `Run` also calls
`ensureGitignore`. It only appends missing lines, so running it every time is safe.

### 4.5 New command: `orchestrator usage`

`orchestrator usage [-repo .]` asks Claude for fresh rate-limit numbers, writes `usage.json`, and prints the
windows:

- It runs `claude -p` with the prompt `Reply with the single word ok.`, no allowed tools,
  `--model` = `agent.usage_probe_model` (new config field, default `haiku`), and `--max-budget-usd 0.05`.
- It records the `rate_limit_event` from the stream (§7.1). If no event arrives, it says so and leaves
  `usage.json` as it was.
- It takes the lock, so it never runs at the same time as a `run`. While a run is in progress, its own events
  keep `usage.json` current anyway.
- When the limit is already hit, the probe's result is a `UsageLimitError`. That is recorded too (§7.2), and
  the command exits 0: it got the answer it asked for.

## 5. Read model (`dashboard`)

```go
type Snapshot struct {
    Config     orchestrator.Config
    ConfigErr  error            // shown, not fatal: the UI still renders what it can
    Plan       task.Plan
    PlanErr    error            // missing before split; invalid after a bad edit
    Slices     []SliceView      // in plan order
    Lock       store.Holder
    LockHeld   bool
    Usage      Usage            // §7
    TotalCost  float64
}

type SliceView struct {
    Spec       task.Spec
    State      task.State       // zero State{Status: pending} when absent
    WaitingOn  []string         // only when pending
    Ready      bool             // pending, nothing to wait on: the next run starts it
    Logs       []LogFile        // newest first
    Stalled    bool             // Step set but the lock is not held (§4.1)
}

type LogFile struct {
    Name     string             // base name; the only handle the UI accepts (§8)
    Kind     LogKind            // agent | checks | split | command
    SliceID  string             // empty for split and command logs
    Phase    string             // implement | revise
    Attempt  int
    Command  string             // run | split | retry | reset | usage, for command logs
    Time     time.Time          // from the <ts> prefix
    Size     int64
    ModTime  time.Time
}
```

- `Load(ws) Snapshot` reads everything. It is cheap: a few small JSON files, plus one directory listing
  (115 files and 53 MB in a real workspace after 20 slices; only names and sizes are read).
- `ParseLogName(name) (LogFile, bool)` uses one regexp per kind. A name that matches none of them is not
  listed and cannot be opened.
- `ReadTranscript(r io.Reader) []Event` turns stream-json into events for the timeline:

| Stream line | Event |
|---|---|
| `system/init` | session started: model, cwd |
| `assistant`, content `text` | agent text (markdown) |
| `assistant`, content `thinking` with non-empty text | thinking, collapsed |
| `assistant`, content `tool_use` | tool call: name + detail (same fields as `agent.toolDetail`) |
| `user`, content `tool_result` | tool result, first 2 000 characters, marked if `is_error` |
| `rate_limit_event` | usage sample (§7), not shown in the timeline |
| `result` | finished: subtype, turns, cost, `permission_denials`, tokens from `modelUsage` |
| anything else, or a line that does not parse | skipped |

  Lines up to 16 MiB are accepted (`bufio.Reader.ReadBytes`, not `Scanner` with its 64 KiB default), because
  tool results can be large.
- `ReadChecks(r) []CheckRun` splits a checks log on the `$ ` lines into command + output.

## 6. UI

### 6.1 Command

```
orchestrator ui [-repo .] [-addr 127.0.0.1:7070] [-open]
```

- `-addr` must resolve to a loopback address. Any other address is refused at startup (§8).
- On start it prints `http://127.0.0.1:7070/?token=<token>` (§8). `-open` runs `open` (macOS) or
  `xdg-open` with that URL.
- It runs until `SIGINT`/`SIGTERM`. On shutdown it sends `SIGTERM` to a running job and waits up to 30 s,
  so the child saves its state, as it does today on Ctrl-C.

### 6.2 Pages

Every page has the same header: repository, base branch, **running indicator** (from the lock holder:
"run · started 3 min ago · pid 4242", or "idle"), and a **usage chip** ("5h 42% · 7d 10%", red at 90% or
more, or "limit hit · resets 23:10").

| Path | Page |
|---|---|
| `/` | **Overview.** Counts per status. Table of slices in plan order: id, title, status badge, current step (for the active slice), waiting on, PR link, cost, last error (first line). Buttons: **Run**, **Split -force** (only when there is no state yet, or behind a confirm). If the plan is missing or invalid: the error, and a link to the SDD. |
| `/sdd` | **Design document**, rendered, with a table of contents built from its headings. |
| `/split` | **The split.** `split-notes.md` rendered; the plan as a table (id, title, depends on, checks); the newest `*-split.jsonl` as a timeline. |
| `/slices/{id}` | **One slice.** Status, the **current step** panel, branch, PR, attempts, cost, last error in full. Its spec rendered. Its attempts grouped by phase: for each attempt, the transcript and the checks log. Buttons: **Retry** (when `needs_human`), **Reset** (when `needs_human` or `pr_open`). |
| `/logs` | Every log file, newest first, filterable by kind and slice. |
| `/logs/{name}` | One log. Agent and split transcripts as a timeline; checks as command blocks; command logs as text. Followed live while the file grows (§6.4). |
| `/usage` | §7.3. |
| `/jobs/{id}` | A job started from the UI: command, start time, exit code, its output live. **Cancel** while running. |

The current-step panel, for a slice in `implementing` or `revising`:

```
┌ 1.5 · implementing ──────────────────────────────────────────┐
│ Step: agent · attempt 2 of 3 · for 12 min                     │
│ Last tool: Bash  go test ./orchestrator/...       40 s ago    │
│ Transcript: 20261220T191953Z-1.5-implement-2-agent.jsonl  →   │
└───────────────────────────────────────────────────────────────┘
```

If `Stalled` is true: "stopped during agent, attempt 2 of 3: the next run resumes it".

### 6.3 Actions (job runner)

| Button | Child process | Shown when |
|---|---|---|
| Run | `orchestrator run -repo <root>` | always (the lock decides) |
| Retry | `orchestrator retry -repo <root> <id>` | status `needs_human` |
| Reset | `orchestrator reset -repo <root> <id>` | status `needs_human` or `pr_open`; a confirm dialog says "Close pull request #N on GitHub first; the worktree and local branch will be deleted" and links the PR |
| Split -force | `orchestrator split -repo <root> -force` | always, behind a confirm ("replaces plan.json and the specs") |
| Check now | `orchestrator usage -repo <root>` | on `/usage` and the usage chip |
| Cancel | `SIGTERM` to the job's process group | a job is running |

- The binary is `os.Executable()`, the same build as the UI. Arguments are a fixed `[]string`, never a
  shell. The slice id must be a plan id that passes `task` id validation, checked before exec.
- The child gets the UI process's environment, which `run` needs for the GitHub token. The orchestrator
  already removes the token before running the agent and the checks.
- **One job at a time** in the UI. A second request gets `409` with "a job is running". If the lock is held
  by another process (cron), the buttons are disabled, with "run in progress (pid N, started …)".
- The child gets its own process group (`SysProcAttr.Setpgid`), so Cancel and shutdown also reach `claude`
  and the check processes.
- A job's stdout and stderr go to a ring buffer of the last 1 MiB, shown on `/jobs/{id}`. The durable copy
  is the command log of §4.3. Jobs are kept in memory (the last 20) and lost when the UI restarts.
- After a job ends, the page reloads the snapshot.

### 6.4 Live updates

- **Server-Sent Events** (`text/event-stream`), stdlib only.
- `/events/snapshot`: every 2 s, the server sends a hash of the snapshot and its inputs (the state file's
  mtime, the plan's mtime, the logs directory, the lock holder). When the hash changes, the page fetches the
  changed fragment. No push protocol beyond that.
- `/events/logs/{name}?offset=N` and `/events/jobs/{id}?offset=N`: once a second, the server sends the bytes
  that were appended. For transcripts it sends only complete lines, already parsed into rendered event
  fragments. The stream ends when the file has not grown for 10 minutes and the lock is not held, or when
  the job ends.
- Without JS, every page still works as plain HTML. The refresh is then manual.

### 6.5 Markdown

- goldmark with the GFM extension (tables, strikethrough, autolinks, task lists) and auto heading IDs.
- **Raw HTML is never rendered** (goldmark's default, without `html.WithUnsafe()`). Links with a
  `javascript:` or `data:` scheme are dropped.
- Relative links in the SDD and the specs are not followed (they point into the repository). They render as
  plain text with the path in a `title`.
- Fenced code blocks keep their language as a class (`language-mermaid`, `language-go`). There is no syntax
  highlighting in v1.
- Rendered once per file per mtime, and cached in memory.

## 7. Claude usage

### 7.1 Where the numbers come from

When `claude -p --output-format stream-json` makes a call, it emits lines like this one:

```json
{"type":"rate_limit_event","rate_limit_info":{
  "status":"allowed","rateLimitType":"five_hour","resetsAt":1797802800,
  "isUsingOverage":false,"overageStatus":"rejected",
  "unifiedWindows":{
    "five_hour":{"status":"allowed","utilization":0.24,"resetsAt":1797802800},
    "seven_day":{"status":"allowed","utilization":0.14,"resetsAt":1798279200}}}}
```

`utilization` is a fraction, from 0 to 1, of the window. `resetsAt` is a Unix time. **The event is not
documented** (Q1), so it is parsed defensively:

- Unknown fields are ignored, and so is an unknown window name. Every window found is shown, not only
  `five_hour` and `seven_day`.
- If a field is missing, the UI shows "unknown" for it and does not fail.
- The raw `rate_limit_info` is kept too, so the UI can show it under "details".

`agent.Request` gets `OnRateLimit func(RateLimit)`, called for each event. `run`, `split` and `usage` pass a
callback that writes `usage.json` atomically (temp file + rename, as `store.Save` does).

### 7.2 `usage.json`

```json
{
  "version": 1,
  "observed_at": "2026-12-20T19:25:02Z",
  "windows": {
    "five_hour": {"status": "allowed", "utilization": 0.24, "resets_at": "2026-12-20T23:00:00Z"},
    "seven_day": {"status": "allowed", "utilization": 0.14, "resets_at": "2026-12-26T09:20:00Z"}
  },
  "overage": {"using": false, "status": "rejected"},
  "raw": { },
  "limit_hit": {"at": "2026-12-20T18:02:11Z", "message": "You've hit your 5-hour limit · resets 11:10pm (America/Sao_Paulo)"}
}
```

- `limit_hit` is written when `run` or `usage` gets an `agent.UsageLimitError`. It is cleared by the next
  event whose window statuses are all `allowed`.
- Only these numbers and the limit message are stored. No prompt, response or credential.

### 7.3 The usage page

```
Claude usage                                   observed 2 min ago   [Check now]
  5-hour window   ████████░░░░░░░░░░░░  42%    resets today 23:00 (in 3 h 35 min)
  7-day window    ██░░░░░░░░░░░░░░░░░░  10%    resets Sat 26 Dec 06:20
  Overage: off (org_level_disabled)
  Last limit hit: today 15:02 — "You've hit your 5-hour limit · resets 11:10pm"

Spend by this orchestrator                                       total $142.30
  slice   phase      attempts  cost     output tokens  cache read
  1.5     implement  3         $7.66    98 098         17.2 M
  …
```

- Times are shown in the browser's time zone. The server sends RFC 3339.
- "Observed" turns amber after 1 h and says "stale: Check now" after 5 h. The 5-hour window may have reset
  since then.
- The spend table sums the `result` events of every transcript (`total_cost_usd`, `modelUsage`), by slice
  and phase. The total matches `state.json`'s `cost_usd` sum except for attempts that died without a
  `result`. The page says so in one line.
- **Check now** runs `orchestrator usage` as a job (§6.3). The probe uses a little of the window itself. The
  button's tooltip says so. Check now is disabled while a run holds the lock, because that run's events are
  already fresh.

## 8. Security

| Threat | Control |
|---|---|
| Another machine on the network | `-addr` must be loopback (`127.0.0.1`, `::1`, `localhost`); anything else is refused at startup. |
| Another local user, or a web page in your browser, calling the API (CSRF, DNS rebinding) | **Session token**: 32 random bytes (`crypto/rand`), printed only in the start URL. The first request with `?token=` sets the cookie `orch_session` (`HttpOnly`, `SameSite=Strict`, `Path=/`) and redirects to the same URL without the token. Every request without a valid cookie gets `401`. The comparison uses `crypto/subtle`. **Host check**: the `Host` header must be the bound loopback host:port, or the request gets `421`. This defeats DNS rebinding. **POST only** for actions, and the `Origin` header, when present, must match. |
| XSS from the SDD, specs or transcripts | `html/template` everywhere. Markdown without raw HTML (§6.5). Transcript text is escaped, never rendered as markdown, except the agent's own `text` parts, which go through the same safe renderer. Header `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`. No inline scripts. Also `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`. |
| Path traversal through `/logs/{name}` or `/slices/{id}` | A log is opened only if `name` is a base name that `ParseLogName` accepts **and** that appears in the directory listing. The path is joined to `LogsDir()` and checked with `filepath.IsLocal`. Spec files come from `plan.json`, already validated to be under `.orchestrator/specs/`. The SDD path comes from `config.json` (`filepath.IsLocal`). The UI never opens any other path. |
| Command injection through actions | Fixed argv, no shell, the id validated against the plan (§6.3). |
| Secrets on screen | The UI never reads or shows env vars. The GitHub token lives only in the process environment. Transcripts may contain whatever the agent read in the repository. That is the same exposure as the files on disk today, now behind the token. |
| Resource abuse | One job at a time. SSE streams are capped at 16 per process. Log responses are paginated: transcripts in pages of 500 events, raw logs in 1 MiB pages. Request bodies are limited to 4 KiB. |

**Trade-offs.** The token is in the start URL, so it lands in the terminal scrollback and the browser
history. It has the same reach as your user account, which can already read these files. The UI assumes the
machine is trusted, just as `run` does.

## 9. Alternatives considered

| Choice | Alternative | Why not |
|---|---|---|
| Child processes for actions | Call `orchestrator.Run` in a goroutine | A panic or a hung agent would take the UI down. Cancel would need context plumbing that the CLI does not have. A cron run would be a different code path. With child processes the CLI stays the single writer, behind the existing lock. |
| SSE and polling files | WebSocket; `fsnotify` | SSE is stdlib, one-way is all we need, and a file changes at most a few times a second. `fsnotify` is a dependency, with platform quirks. |
| goldmark | A markdown subset written by hand; marked.js + DOMPurify in the browser | A hand-written parser gets tables and nested lists wrong and needs its own tests. JS libraries would have to be vendored (the agent cannot download them) and need a strict CSP exception. goldmark is pure Go, well maintained, safe by default, and confined to `ui`. This breaks "standard library only"; the README says so. |
| Server-rendered HTML | React or Svelte SPA | A build toolchain, `node_modules`, and a second language, for a handful of pages. |
| Explicit `Step` in state | Infer the step from which log file is newest | Inference breaks on the edge cases (publishing, a killed run, a resumed session). Explicit is simple and is tested where it is set. |

## 10. Implementation slices

Every slice uses the `go` check. They form a chain, so each pull request builds on the merged previous one
and no two slices touch the same templates at once.

```mermaid
flowchart LR
  s11[1.1 step + lock holder + command log] --> s12[1.2 usage capture + usage command]
  s12 --> s13[1.3 dashboard read model]
  s13 --> s14[1.4 ui skeleton + overview]
  s14 --> s15[1.5 documents: SDD, split, slice]
  s15 --> s16[1.6 logs + live tail]
  s16 --> s17[1.7 actions + jobs]
  s17 --> s18[1.8 usage page]
```

### 1.1 Current step, lock holder, command log

Scope: §4.1, §4.2, §4.3. `task.Step`, the `Step`/`StepStartedAt` fields, and the places in `run.go` that set
and clear them. `store.Holder` and the lock line. The fan-out slog handler in `main.go`, with
`logs/<ts>-<command>[-<id>].log`.

Acceptance:
- `task` tests: `Retry` and `Reset` clear `Step`. Moving to `pr_open`, `needs_human` or `merged` clears
  `Step`.
- `orchestrator` tests, with a fake `claude` script and a fake check command that fails once: during the
  run, `state.json` goes through `agent` → `checks` → `agent` → `checks` → `publishing`, and the step is
  cleared at the end. Observe it with a check command that copies `state.json` aside.
- `store` tests (new file): `Holder` returns `held=false` and the stale line after the process that wrote
  it has unlocked or exited, and `held=true` with the line while another file descriptor holds the lock.
- `go run ./cmd/orchestrator status` still works on a `state.json` without the new fields.

### 1.2 Usage capture and `orchestrator usage`

Scope: §4.4, §4.5, §7.1, §7.2. `agent.RateLimit`, `Request.OnRateLimit`, the parsing of `rate_limit_event`.
`orchestrator.Usage` (load/save `usage.json`). The callbacks in `run` and `split`. `limit_hit` on
`UsageLimitError`. The `usage` command and `agent.usage_probe_model`. The gitignore entry. README section.

Acceptance:
- `agent` tests: an event with both windows, with an unknown extra window, with missing fields, and a
  malformed one (skipped without error).
- `orchestrator` tests: the probe, with a fake `claude`, writes `usage.json`. A probe without an event leaves
  an existing file unchanged. A probe that hits the usage limit records `limit_hit` and returns nil.
- `LoadConfig` accepts `usage_probe_model` and defaults it to `haiku`.

### 1.3 Read model (`dashboard`)

Scope: §5. `Snapshot`, `SliceView`, `LogFile`, `Load`, `ParseLogName`, `ReadTranscript`, `ReadChecks`,
`Stalled`, plus the spend aggregation of §7.3 (a function returning rows; no HTML).

Acceptance:
- Tests on temp directories: a workspace with no plan (`PlanErr` set, no panic), an invalid config
  (`ConfigErr`), slices in every status, and a stalled step.
- `ParseLogName` accepts every name pattern of §2, including the older `-split.json`, and rejects `../x`,
  `a/b`, empty names and unknown suffixes.
- `ReadTranscript`: every row of the table in §5, a 2 MiB line, and a truncated last line (skipped).
- Testdata: a small hand-written transcript under `dashboard/testdata/`, never a copy of a real log.

### 1.4 UI skeleton and overview

Scope: §6.1, §6.2 (header and `/`), §8 in full. The `ui` package, the `ui` command, embedded templates and
CSS, the security middleware, `/events/snapshot`. The overview page with its table and badges, read-only.
There are no action buttons yet.

Acceptance (`httptest`):
- Without the cookie: `401`. With `?token=`: the cookie is set, then a redirect. A wrong token: `401`. A
  wrong `Host`: `421`.
- A non-loopback `-addr` is refused.
- Every response carries the CSP and the other headers of §8.
- The overview renders a fixture workspace: the status counts, a pending slice with its "waiting on", and
  the error of a missing plan.

### 1.5 Documents: SDD, split, slice

Scope: §6.5, and the `/sdd`, `/split` and `/slices/{id}` pages, without the logs part (only links to the
log files). Adds `github.com/yuin/goldmark` to `go.mod`.

Acceptance:
- Markdown tests: a GFM table renders. `<script>`, `<img onerror=…>` and raw HTML blocks come out escaped
  or dropped. A `javascript:` link is dropped. A relative link becomes text.
- `/slices/{id}` for an unknown id: `404`. A spec path outside `specs/` is never opened, even if `plan.json`
  was edited to point there (the plan fails validation, and the page shows that error).

### 1.6 Logs and live tail

Scope: `/logs`, `/logs/{name}`, the attempt groups on `/slices/{id}`, the current-step panel (§6.2), and
`/events/logs/{name}` (§6.4).

Acceptance:
- Path traversal attempts on `/logs/{name}` (`..%2f`, absolute paths, names outside the listing) get `404`.
- Live tail test: append lines to a transcript while a test client reads the SSE stream; it receives each
  complete line once, and a half-written line only after it is completed.
- Pagination of a transcript with 1 200 events.

### 1.7 Actions and jobs

Scope: §6.3, `/jobs/{id}`, `/events/jobs/{id}`, the buttons on `/` and `/slices/{id}`, the confirm dialogs,
Cancel, and shutdown handling.

Acceptance:
- The job runner is tested with a fake executable in place of `os.Executable()`, injected through the
  runner's constructor: argv is exactly as in §6.3. A second job gets `409`. Cancel sends `SIGTERM` to the
  process group. The exit code and output are captured.
- An action whose id is not in the plan gets `400`, without exec.
- With the lock held by another process, the buttons render disabled and `POST` gets `409`.
- POST without a matching `Origin`: `403`.

### 1.8 Usage page

Scope: §7.3, the header chip with its colors, and Check now through the job runner.

Acceptance:
- Rendering tests for a fresh `usage.json`, a stale one, a missing one ("no data yet: Check now"), one with
  `limit_hit`, and one with an unknown window.
- The spend table sums a fixture of transcripts correctly, and notes attempts without a `result`.
- Check now is disabled while the lock is held.

## 11. Open questions

| Id | Question | How the slices stay unblocked |
|---|---|---|
| Q1 | `rate_limit_event` is not documented and may change. Is there a supported way to read plan usage headless? | Defensive parsing (§7.1). Everything sits behind `agent.RateLimit`, so a different source only changes `agent`. |
| Q2 | Render Mermaid (the SDDs use it)? It needs a vendored `mermaid.min.js` (about 3 MB) and a CSP that allows it. | v1 shows code blocks with the `language-mermaid` class. A later slice can add the vendored file, put in by a human, without touching the markdown code. |
| Q3 | Does the probe emit `rate_limit_event` on every call, or only when the numbers change? | If 1.2 finds that a trivial call emits none, `usage` says "no fresh data" and the UI shows the last observation. Nothing else depends on it. |
| Q4 | Should Run be blocked when the 5-hour window is above some threshold? | Out of scope. `usage.json` makes it a small change in `run` later. |

## 12. Later (not in these slices)

- An auto-run toggle in the UI (run, wait N minutes, run again), so cron is not needed.
- Several repositories in one UI.
- Diff view of a slice's worktree before publishing.
- Notifications (desktop or Slack) on `needs_human` and on `pr_open`.
