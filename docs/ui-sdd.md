# SDD: agent-orchestrator, hexagonal core and web UI

| Field | Value |
|---|---|
| Status | Draft |
| Name | `agent-orchestrator` (renamed from `go-agent-orchestrator`; the binary is still `orchestrator`) |
| Author | Mauricio Zanetti Salomao |
| Date | 2026-12-20 |
| Revision 2 | Hexagonal layout first (§3, slices 0.1–0.4), then the UI as a second driving adapter (slices 1.1–1.8) |
| Built by | the orchestrator itself: `split` reads this document, `run` implements §11 one slice at a time |

## Why this exists

I started this tool because I wanted something **very custom**, made for the way I like to work, instead of
adapting myself to a general-purpose agent platform.

- **Many tasks, one reviewer.** I work through many tasks at once: a design becomes a plan of slices, an
  agent works the slices one at a time, and I review and merge every pull request myself. The tool follows
  that loop exactly: one slice per pull request, wait for my merge, act only on reviews from me. It has no
  features I would never use.
- **Few dependencies, so security is predictable.** Every third-party module is code I did not write and
  must keep patching. I want to stop running after a new CVE in some transitive dependency every few weeks.
  So the orchestrator uses the Go standard library, and calls `git` and `claude` as programs I already trust
  on my machine. The attack surface is the standard library, which I update with Go itself, plus those two
  programs. That makes `go.mod` a security decision. The policy is in §1.3, and this document keeps it, the
  UI included.
- **Small enough to read.** I can read the whole tool in an afternoon, so I know what runs on my machine with
  my credentials. That matters more for a tool that runs code an agent wrote.

## 1. Purpose

The orchestrator runs from the terminal today. To learn what it is doing you read `status`, `state.json` and
the JSONL transcripts under `.orchestrator/logs/`. To act on it you type `run`, `retry <id>` or
`reset <id>`.

This project does two things, in this order:

1. **It restructures the code as a hexagon** (ports and adapters): the core (domain + use cases) imports only
   the standard library, and git, GitHub, Claude, the file system and the check commands are adapters behind
   ports. The behaviour does not change. That makes the use cases testable with in-memory fakes; today
   `run.go` (600 lines, the heart of the tool) has almost no tests of its decisions. It also gives the UI a
   clean place to plug in.
2. **It adds `orchestrator ui`**, a local web UI for one target repository, as a second driving adapter next
   to the CLI. In it you can:
   - read the **design document** (the SDD) and the **split** (split notes, `plan.json`, one spec per slice),
     with the markdown rendered;
   - see **where every slice is**: its status, dependencies, pull request, cost, and for the slice in
     progress, **the current step** (agent attempt *n* of *max*, checks, publishing);
   - read the **logs**: agent transcripts as a readable timeline, check output, and each command's own log,
     followed live while a command runs;
   - **act**: `run`, `retry`, `reset`, `split -force`, cancel a running command;
   - **see your Claude usage**: the 5-hour and 7-day windows (utilization and reset time), the last time a
     run hit the limit, the spend per slice. A **Check now** button gets fresh numbers.

### 1.1 Goals

- **Hexagonal, without ceremony.** Domain, driving ports, driven ports, services, adapters. No DI framework:
  dependencies are wired by hand in each CLI command. Interfaces only where there is a port.
- **The refactor changes no behaviour.** Same commands, flags, output, file formats, branch names, prompts,
  PR texts. Every existing test still passes (moved with its code).
- One command, one binary: `orchestrator ui -repo ../my-service`, opened in the browser.
- **The CLI stays the only writer.** The UI never writes `state.json`, `plan.json` or the worktrees. Every
  action runs the orchestrator's own subcommand as a child process. The existing lock, state machine and
  crash safety keep working unchanged, and a run started from cron shows up in the UI like one started from
  the UI.
- No frontend build step: server-rendered `html/template`, a little vanilla JS, embedded with `embed`.
- Safe on a developer machine: loopback only, a session token, no raw HTML from markdown (§9).

### 1.2 Non-goals

- Hosting the UI for a team, or exposing it beyond `127.0.0.1`.
- Editing the plan, specs or config in the browser. You edit them in your editor and commit them, as today.
- Several repositories in one UI process. Run one `orchestrator ui` per repository, each on its own port.
- A scheduler ("keep running every 10 minutes"). Cron does that today; see §13.
- Rendering Mermaid diagrams in v1. They show as code blocks (Q2).
- Replacing the stdlib `flag` CLI with a CLI framework.

### 1.3 Dependency policy

- **`go.mod` has no `require` lines.** Every slice in §11 keeps it that way. The `go` check would not
  notice a new dependency, so the import test of slice 0.1 also fails when `go.mod` gains a `require`.
- Before adding a module, a later design must say what it replaces, why the standard library cannot do it,
  and how its updates will be followed. "It saves a few hundred lines" is not enough.
- No frontend dependencies either: no npm, no vendored JS or CSS libraries. The browser loads only files from
  this repository.
- External programs are allowed only when they are already on the machine for other reasons (`git`, `claude`,
  the commands in `checks`). They are called with fixed argv, never through a shell built from input.
- The cost is clear: we write and test a little more code ourselves (the markdown renderer of §7.5, SSE,
  the job runner). The tests and fuzzing (§11) are how that code earns its trust.

## 2. What exists today

The only dependency is the standard library. The packages are split by technology, and the use cases call
the concrete types directly:

| Package | Role |
|---|---|
| `cmd/orchestrator` | flag parsing; one `switch` case per command (`init`, `split`, `run`, `status`, `retry`, `reset`) |
| `orchestrator` | the use cases (`Init`, `Split`, `Run`, `Status`, `Retry`, `Reset`), and also `Workspace` (paths), `Config` (types, presets, JSON loading), the prompts, the check runner (`os/exec`), log files, env filtering |
| `task` | `Spec`, `State`, `Status` and its state machine, `Plan` (`Validate`, `Next`, `WaitingOn`, JSON loading), `BranchName` |
| `store` | `Load`/`Save` of `state.json` (atomic: temp file + rename), `Lock` (non-blocking `flock` on `run.lock`) |
| `agent` | runs `claude -p --output-format stream-json`, parses events, idle timeout, `UsageLimitError` |
| `git` | `git` as a program: `Fetch`, `RefExists`, `EnsureWorktree`, `RemoveWorktree`, `DeleteBranch`, `ChangedPaths`, `CommitAll`, `CommitsAhead`, `DiffNames`, `FastForward`, `Push` |
| `github` | GitHub REST: `FindOpenPR`, `CreatePR`, `GetPR`, `ListReviews`, `ListReviewComments`, `Comment` |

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
3. **Usage.** The stream already carries the account's rate-limit windows (§8), but the orchestrator ignores
   them. When the limit is hit, the reset time is printed and then lost.

Slices 1.1 and 1.2 add these three things. The UI slices only read them.

## 3. Hexagonal layout

```
cmd/orchestrator/main.go             # calls cli.Execute(ctx, os.Args[1:]); nothing else
pkg/apperrors/                       # typed errors (structs implementing error)
internal/core/domain/                # entities and value objects; no I/O
internal/core/port/in/               # driving ports: one interface per use case
internal/core/port/out/              # driven ports: what the core needs from the outside
internal/core/service/               # use-case implementations
internal/adapter/in/cli/             # stdlib flag; one file per command; wiring by hand
internal/adapter/in/httpui/          # the web UI (slices 1.4–1.8)
internal/adapter/out/claude/         # claude -p: the coding agent, transcript parsing, the usage probe
internal/adapter/out/gitcli/         # git as a program
internal/adapter/out/githubapi/      # GitHub REST
internal/adapter/out/filestore/      # every file under .orchestrator/, plus the design document
internal/adapter/out/checkrun/       # runs the check and preflight commands; writes and parses checks logs
internal/platform/logging/           # slog setup, the fan-out handler of §5.3
```

```mermaid
flowchart LR
  subgraph in[driving adapters]
    cli[cli]
    httpui[httpui]
  end
  subgraph core
    pin[port/in] --> svc[service] --> dom[domain]
    svc --> pout[port/out]
  end
  subgraph out[driven adapters]
    claude[claude]
    gitcli[gitcli]
    githubapi[githubapi]
    filestore[filestore]
    checkrun[checkrun]
  end
  cli --> pin
  httpui --> pin
  httpui -. "actions: exec orchestrator &lt;command&gt;" .-> cli
  claude --> pout
  gitcli --> pout
  githubapi --> pout
  filestore --> pout
  checkrun --> pout
```

### 3.1 Rules

- `internal/core/...` imports only the standard library and `pkg/apperrors`. No `os/exec`, no `net/http`, no
  `encoding/json` of external formats, no file paths beyond what a port returns. (`encoding/json` struct tags
  on domain types are not allowed either: the JSON shapes belong to `filestore`.)
- Adapters depend on ports, never the reverse. Adapters do not import each other; only `cli` (the composition
  root) imports adapters, and `httpui` imports only `port/in`, `domain` and `apperrors`.
- Every adapter asserts its ports at compile time: `var _ out.StateStorer = (*Store)(nil)`.
- Services take their ports through functional options: `service.NewRunner(service.WithStateStorer(s), …)`.
  No check that an option was given; a missing one is a wiring bug caught by the command's own test.
- Interfaces end in **-er**. No `util` package.
- `New…` constructors go at the end of the file, after the methods.

### 3.2 Domain (`internal/core/domain`)

Moved from `task` and `orchestrator`, without JSON tags:

| Type | From |
|---|---|
| `Spec`, `Plan` (`Validate`, `Next`, `WaitingOn`), `BranchName` | `task` |
| `State`, `Status`, the transitions, `MoveTo`, `Fail`, `Retry`, `Reset` | `task` |
| `Step` (new, §5.1) | — |
| `Config`, `AgentConfig`, `DefaultConfig`, `PresetConfig`, `PresetNames`, `Validate` | `orchestrator/config.go` |
| `Review`, `Feedback` (the reviewer filter) | `orchestrator/feedback.go` |
| `PullRequest` (number, URL, state, merged) | `github` |
| `CodeRequest`, `CodeResult` (prompt, dir, resume session, callbacks; text, session, cost, turns, denials) | `agent` |
| `RateLimit`, `Usage` (new, §8) | — |
| `LogFile`, `LogKind`, `AgentEvent`, `CheckRun`, `LockHolder`, `Snapshot`, `SliceView` (new, §6) | — |

The prompts (`prompts.go`) are domain logic: they decide what the agent is told. They move to
`internal/core/service/prompts.go` unchanged.

### 3.3 Driving ports (`internal/core/port/in`)

| Interface | Methods | Used by |
|---|---|---|
| `Initializer` | `Init(ctx, InitOptions) error` | cli |
| `Splitter` | `Split(ctx, force bool) (SplitResult, error)` | cli |
| `Runner` | `Run(ctx) error` — one unit of work | cli |
| `Retrier` | `Retry(ctx, id string) error` | cli |
| `Resetter` | `Reset(ctx, id string) error` | cli |
| `UsageProber` | `Probe(ctx) (domain.Usage, error)` (slice 1.2) | cli |
| `BoardReader` | `Snapshot(ctx)`, `Transcript(ctx, name, page)`, `Checks(ctx, name)`, `CommandLog(ctx, name, offset)`, `Document(ctx, DocRef)` (slice 1.3) | cli `status`, httpui |

`status` becomes a CLI view over `BoardReader.Snapshot`, so the terminal and the UI show the same thing.

### 3.4 Driven ports (`internal/core/port/out`)

| Interface | Methods | Adapter |
|---|---|---|
| `ConfigStorer` | `Load() (domain.Config, error)`, `Create(domain.Config) error` (writes config + gitignore) | filestore |
| `PlanReader` | `Read() (domain.Plan, error)` | filestore |
| `StateStorer` | `Load() (map[string]*domain.State, error)`, `Save(map[string]*domain.State) error` | filestore |
| `Locker` | `Lock(command string, args []string) (unlock func(), error)`, `Holder() (domain.LockHolder, bool, error)` | filestore |
| `DocumentReader` | `SDD()`, `SplitNotes()`, `Spec(path)` → content + mod time; only those paths | filestore |
| `LogStorer` | `Create(name) (io.WriteCloser, error)`, `List() ([]domain.LogFile, error)`, `Open(name) (io.ReadCloser, error)` | filestore |
| `UsageStorer` | `Load() (domain.Usage, error)`, `Save(domain.Usage) error` (slice 1.2) | filestore |
| `Coder` | `Code(ctx, domain.CodeRequest) (domain.CodeResult, error)` | claude |
| `TranscriptParser` | `Parse(io.Reader) []domain.AgentEvent` (slice 1.3) | claude |
| `RepoManager` | the `git` methods of §2, on a directory | gitcli |
| `PullRequester` | the `github` methods of §2 | githubapi |
| `CheckRunner` | `Run(ctx, dir string, commands []string) domain.CheckReport`, `Preflight(ctx, dir, commands) error`, `Parse(io.Reader) []domain.CheckRun` | checkrun |

`io.Reader`/`io.WriteCloser` in port signatures are standard library and allowed. Clock: services call
`time.Now()`; tests compare with tolerance or check order, as today. No clock port.

The env filtering (`secretEnv`, `agentEnv`) moves to `claude` and `checkrun`: removing the GitHub token from
child processes is the adapters' job. Both keep using the same list, defined once in `internal/platform`.

### 3.5 Typed errors (`pkg/apperrors`)

| Error | Raised by | Used for |
|---|---|---|
| `UsageLimitError{Message}` | claude | `run` pauses without spending an attempt (today `agent.UsageLimitError`) |
| `LockHeldError{Holder}` | filestore | CLI message (unchanged text); httpui answers `409` |
| `InvalidTransitionError{ID, From, To}` | domain | `retry`/`reset` on the wrong status; httpui answers `409` |
| `NotFoundError{Kind, ID}` | services | unknown slice id or log name; httpui answers `404` |
| `InvalidPlanError{Problems []error}` | domain | the plan fails validation; shown in full |

Error texts stay as they are today, so the CLI output does not change.

## 4. Use cases (`internal/core/service`)

Each use case starts with a doc comment that explains it through a **worked example**. For `Runner` the
example walks through the decision order:

```go
// Runner does one unit of work per call and returns.
//
// Example: plan 1.1 → 1.2 → 1.3, max_open_prs 1.
//
//	state before                     what Run does
//	1.1 pr_open, PR merged on GitHub → reconcile: 1.1 merged, worktree removed
//	1.2 implementing (killed run)    → resumes 1.2 in its saved session; nothing else this call
//	1.2 pr_open, new review by owner → moves 1.2 to revising, agent addresses it, replies, back to pr_open
//	1.2 pr_open, no new review       → 1 open PR = max_open_prs: logs "waiting for review", returns
//	1.2 merged, 1.3 pending          → implements 1.3: agent, checks fail, agent again, checks pass,
//	                                   commit, push, PR; step agent→checks→agent→checks→publishing
//	agent hits the usage limit       → returns; status, attempts and session unchanged
```

## 5. Changes to the CLI behaviour (what the UI needs)

These are the only behaviour changes, and they come after the refactor.

### 5.1 The current step (`domain.State`)

New fields, written by `Runner` each time the step changes and saved right away:

```go
Step          Step      // "agent" | "checks" | "publishing"; empty when no run is working on the slice
StepStartedAt time.Time
```

| When | Step |
|---|---|
| before each agent attempt (implement or revise) | `agent` |
| before running the checks | `checks` |
| after the checks pass, before commit/push/PR or review reply | `publishing` |
| on `pr_open`, `needs_human`, `merged`, or when the run returns | cleared |

```mermaid
stateDiagram-v2
  [*] --> agent: attempt n starts
  agent --> checks: agent finished
  checks --> agent: checks failed, attempts left
  checks --> publishing: checks passed
  publishing --> [*]: pr_open (step cleared)
  checks --> [*]: failed max_attempts times → needs_human (step cleared)
  agent --> [*]: usage limit → run returns (step cleared, status kept)
```

`filestore` maps them to `step` and `step_started_at` in `state.json`, both `omitempty`, so older files load.
The phase comes from the status. The attempt is `Attempts`, out of `max_attempts`. A run killed with
`SIGKILL` can leave a step set. The UI knows that because nobody holds the lock (§5.2), and shows "stopped
during <step>".

### 5.2 Who holds the lock (`run.lock`)

After `Locker.Lock` takes the `flock`, `filestore` writes one JSON line to the lock file. On unlock it
truncates the file:

```json
{"pid": 4242, "command": "run", "args": ["-repo", "."], "started_at": "2026-12-20T19:19:53Z"}
```

`Locker.Holder()` tries the lock without blocking:

- If it gets the lock, nobody holds it: it releases the lock right away and returns `held=false`.
- If it does not, it parses the line and returns it with `held=true`.

The content alone never decides whether the lock is held, because a crash leaves stale content behind.

Trade-off: while `Holder` holds the lock for those microseconds, a cron `run` that starts at that exact
moment fails with "another orchestrator run holds …" and runs again on the next tick. That is acceptable.
The alternative, checking the PID with `kill(pid, 0)`, is fooled when the PID is reused.

### 5.3 The command log

Every command that takes the lock (`run`, `split`, `retry`, `reset`, `usage`) also writes its slog output, in
the same text format, to `logs/<ts>-<command>.log` (`logs/<ts>-retry-<id>.log` for `retry` and `reset`). The
file has mode `0600`, like the other logs. If it cannot be created, the command still runs.
`internal/platform/logging` provides a handler that writes to stderr and to that file.

### 5.4 Usage (`.orchestrator/usage.json`)

See §8. `usage.json` joins the gitignored list. Because `init` refuses an existing config, `Runner` also makes
sure the gitignore entries are there (only missing lines are appended).

### 5.5 New command: `orchestrator usage`

`orchestrator usage [-repo .]` asks Claude for fresh rate-limit numbers, saves them, and prints the windows:

- `claude` runs `claude -p` with the prompt `Reply with the single word ok.`, no allowed tools, `--model` =
  `agent.usage_probe_model` (new config field, default `haiku`), and `--max-budget-usd 0.05`.
- It records the `rate_limit_event` from the stream (§8.1). If no event arrives, it says so and leaves
  `usage.json` as it was.
- It takes the lock, so it never runs at the same time as a `run`.
- When the limit is already hit, the result is a `UsageLimitError`. That is recorded too (§8.2), and the
  command exits 0: it got the answer it asked for.

## 6. Read model (`BoardReader`)

`service.Board` implements `in.BoardReader` over the driven ports. It never writes.

```go
type Snapshot struct {
    Config     Config
    ConfigErr  error            // shown, not fatal: the UI still renders what it can
    Plan       Plan
    PlanErr    error            // missing before split; invalid after a bad edit
    Slices     []SliceView      // in plan order
    Lock       LockHolder
    LockHeld   bool
    Usage      Usage            // §8
    TotalCost  float64
}

type SliceView struct {
    Spec       Spec
    State      State            // zero State{Status: pending} when absent
    WaitingOn  []string         // only when pending
    Ready      bool             // pending, nothing to wait on: the next run starts it
    Logs       []LogFile        // newest first
    Stalled    bool             // Step set but the lock is not held (§5.1)
}

type LogFile struct {
    Name     string             // base name; the only handle the UI accepts (§9)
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

- `Snapshot` reads a few small files plus one directory listing (115 files and 53 MB in a real workspace
  after 20 slices; only names and sizes are read).
- `filestore` parses log names with one regexp per kind. A name that matches none of them is not listed and
  cannot be opened.
- `claude.TranscriptParser` turns stream-json into `AgentEvent`s; the core never sees stream-json:

| Stream line | Event |
|---|---|
| `system/init` | session started: model, cwd |
| `assistant`, content `text` | agent text (markdown) |
| `assistant`, content `thinking` with non-empty text | thinking, collapsed |
| `assistant`, content `tool_use` | tool call: name + detail (the same fields as today's `toolDetail`) |
| `user`, content `tool_result` | tool result, first 2 000 characters, marked if `is_error` |
| `rate_limit_event` | usage sample (§8), not shown in the timeline |
| `result` | finished: subtype, turns, cost, `permission_denials`, tokens from `modelUsage` |
| anything else, or a line that does not parse | skipped |

  Lines up to 16 MiB are accepted (`bufio.Reader.ReadBytes`, not `Scanner` with its 64 KiB default).
- `checkrun.Parse` splits a checks log on the `$ ` lines into command + output.
- A JSONL line that is only half written is skipped, and picked up on the next read.

## 7. UI (`internal/adapter/in/httpui`)

### 7.1 Command

```
orchestrator ui [-repo .] [-addr 127.0.0.1:7070] [-open]
```

- `-addr` must resolve to a loopback address. Any other address is refused at startup (§9).
- On start it prints `http://127.0.0.1:7070/?token=<token>` (§9). `-open` runs `open` (macOS) or `xdg-open`.
- It runs until `SIGINT`/`SIGTERM`. On shutdown it sends `SIGTERM` to a running job and waits up to 30 s,
  so the child saves its state, as it does today on Ctrl-C.

### 7.2 Pages

Every page has the same header: repository, base branch, **running indicator** (from the lock holder:
"run · started 3 min ago · pid 4242", or "idle"), and a **usage chip** ("5h 42% · 7d 10%", red at 90% or
more, or "limit hit · resets 23:10").

| Path | Page |
|---|---|
| `/` | **Overview.** Counts per status. Table of slices in plan order: id, title, status badge, current step (for the active slice), waiting on, PR link, cost, last error (first line). Buttons: **Run**, **Split -force** (behind a confirm). If the plan is missing or invalid: the error, and a link to the SDD. |
| `/sdd` | **Design document**, rendered, with a table of contents built from its headings. |
| `/split` | **The split.** `split-notes.md` rendered; the plan as a table (id, title, depends on, checks); the newest `*-split.jsonl` as a timeline. |
| `/slices/{id}` | **One slice.** Status, the **current step** panel, branch, PR, attempts, cost, last error in full. Its spec rendered. Its attempts grouped by phase: for each attempt, the transcript and the checks log. Buttons: **Retry** (when `needs_human`), **Reset** (when `needs_human` or `pr_open`). |
| `/logs` | Every log file, newest first, filterable by kind and slice. |
| `/logs/{name}` | One log. Agent and split transcripts as a timeline; checks as command blocks; command logs as text. Followed live while the file grows (§7.4). |
| `/usage` | §8.3. |
| `/jobs/{id}` | A job started from the UI: command, start time, exit code, its output live. **Cancel** while running. |

How the pages link:

```mermaid
flowchart LR
  overview["/ overview"] --> slice["/slices/{id}"]
  overview --> sdd["/sdd"]
  overview --> split["/split"]
  overview --> logs["/logs"]
  overview --> usage["/usage"]
  slice --> log["/logs/{name}"]
  logs --> log
  split --> log
  overview -- "Run, Split -force" --> job["/jobs/{id}"]
  slice -- "Retry, Reset" --> job
  usage -- "Check now" --> job
  job -- "when it ends" --> overview
```

The current-step panel, for a slice in `implementing` or `revising`:

| Field | Example | Source |
|---|---|---|
| Title | `1.5 · implementing` | `Spec.ID`, `State.Status` |
| Step | `agent · attempt 2 of 3 · for 12 min` | `State.Step`, `Attempts`, `max_attempts`, `StepStartedAt` |
| Last tool | `Bash go test ./internal/... · 40 s ago` | the last `tool_use` event of the newest transcript of this slice |
| Transcript | `20261220T191953Z-1.5-implement-2-agent.jsonl`, linked to `/logs/{name}` | the newest agent log of this slice |

If `Stalled` is true, the Step field reads "stopped during agent, attempt 2 of 3: the next run resumes it".

### 7.3 Actions (job runner)

The UI reads through `in.BoardReader`, but it does **not** call `Runner`, `Retrier` or `Resetter` in-process.
It runs the CLI as a child process, so a mutation always goes through the same code path, lock and signal
handling as a terminal or cron run (§10).

| Button | Child process | Shown when |
|---|---|---|
| Run | `orchestrator run -repo <root>` | always (the lock decides) |
| Retry | `orchestrator retry -repo <root> <id>` | status `needs_human` |
| Reset | `orchestrator reset -repo <root> <id>` | status `needs_human` or `pr_open`; a confirm dialog says "Close pull request #N on GitHub first; the worktree and local branch will be deleted" and links the PR |
| Split -force | `orchestrator split -repo <root> -force` | always, behind a confirm ("replaces plan.json and the specs") |
| Check now | `orchestrator usage -repo <root>` | on `/usage` and the usage chip |
| Cancel | `SIGTERM` to the job's process group | a job is running |

- The binary is `os.Executable()`, the same build as the UI. Arguments are a fixed `[]string`, never a
  shell. The slice id must be a plan id that passes domain id validation, checked before exec.
- The child gets the UI process's environment, which `run` needs for the GitHub token. The adapters already
  remove the token before running the agent and the checks.
- **One job at a time** in the UI. A second request gets `409`. If the lock is held by another process
  (cron), the buttons are disabled, with "run in progress (pid N, started …)".
- The child gets its own process group (`SysProcAttr.Setpgid`), so Cancel and shutdown also reach `claude`
  and the check processes.
- A job's stdout and stderr go to a ring buffer of the last 1 MiB. The durable copy is the command log of
  §5.3. Jobs are kept in memory (the last 20) and lost when the UI restarts.
- After a job ends, the page reloads the snapshot.

### 7.4 Live updates

- **Server-Sent Events** (`text/event-stream`), stdlib only.
- `/events/snapshot`: every 2 s, the server sends a hash of the snapshot inputs (the state file's mtime, the
  plan's mtime, the logs listing, the lock holder). When the hash changes, the page fetches the changed
  fragment.
- `/events/logs/{name}?offset=N` and `/events/jobs/{id}?offset=N`: once a second, the server sends the bytes
  that were appended. For transcripts it sends only complete lines, already rendered as event fragments. The
  stream ends when the file has not grown for 10 minutes and the lock is not held, or when the job ends.
- Without JS, every page still works as plain HTML. The refresh is then manual.

### 7.5 Markdown

A small renderer, written for this tool against the standard library, in `httpui/markdown` (§1.3). It does
not try to be CommonMark. It covers what SDDs and specs actually use, and everything else comes out as plain
text.

| Supported | Notes |
|---|---|
| ATX headings `#`…`######` | `id` from the text (lowercase, non-alphanumerics → `-`, de-duplicated), for the table of contents |
| Paragraphs, hard line breaks | lines joined with a space |
| Fenced code blocks (`` ``` `` and `~~~`) | the info string becomes `class="language-<word>"`; the content is only escaped |
| Unordered (`-`, `*`) and ordered (`1.`) lists | nesting by indentation, up to 6 levels; deeper is kept flat |
| Blockquotes `>` | nested blocks allowed |
| Pipe tables with a `---` separator row | alignment from `:---:`; `\|` escapes a pipe; cells hold inline markup |
| Horizontal rule `---` | |
| Inline: code spans, `**bold**`, `*italic*` / `_italic_`, `~~strike~~`, `[text](url)`, `<https://…>` | no reference-style links, no images |

Safe by construction:

- The renderer writes only its own tags. **Every** piece of source text goes through `html.EscapeString`. Raw
  HTML in the source therefore shows as text; there is no passthrough to turn on.
- A link becomes `<a>` only for `http:`, `https:`, `mailto:` or a `#fragment`, with
  `rel="noopener noreferrer"`. Any other scheme (`javascript:`, `data:`, …) and relative paths render as
  plain text, with the target in a `title`. Relative links point into the repository, which the UI does not
  serve.
- Linear time: no regexp backtracking on user text, one pass for blocks, one per inline run. Input over
  4 MiB is shown as escaped plain text, not parsed.
- Output is `template.HTML` only from this function; nothing else in `httpui` creates `template.HTML`.

There is no syntax highlighting in v1. A document is rendered once per mtime and cached in memory.

### 7.6 Theme: the player skin

The UI looks like a late-90s desktop media player: dark beveled windows, a green display, transport buttons,
a playlist. The metaphor fits the tool. The plan is a playlist of slices, `run` plays the next one, and the
display shows what is playing now and for how long.

**An original skin, in the style of the era.** It copies no existing player. No product names, logos, skin
files or bitmaps from any player or skin. Everything is drawn with CSS: borders, gradients, shadows and text.
A test fails if an embedded file contains the name of a real player (`winamp`, any case).

**What the theme may use**, inside the CSP of §9 and the dependency policy of §1.3:

- One stylesheet, `static/app.css`. Colors are CSS custom properties, defined once in its `:root` block
  (table below). Rules use only `var(--…)`. No color literal appears outside `:root`.
- System fonts only. Display text: `ui-monospace, "SF Mono", Menlo, Consolas, monospace`. Reading text:
  `system-ui, sans-serif`. No font files, no image files, no `@import`, no `url()` outside `data:`.
- No inline `style=` attribute (§9 already forbids inline styles). So bar heights and widths come from
  classes: `lvl-0` … `lvl-20`, one level per 5% (`lvl-N` for a value in `[5N, 5N+5)` percent, 100% is
  `lvl-20`). The number is always printed next to the bar as well.

| Token | Value | Used for |
|---|---|---|
| `--chrome` | `#2b2f3a` | window bodies, buttons |
| `--chrome-light` | `#4a5263` | top and left bevel edges |
| `--chrome-dark` | `#14161b` | bottom and right bevel edges, pressed buttons |
| `--title-from`, `--title-to` | `#1c2a52`, `#3a5aa8` | title bar gradient |
| `--title-text` | `#e6e9f0` | title bar text |
| `--display-bg` | `#050a06` | display panels, job output |
| `--display-text` | `#3cff5a` | display text, bars |
| `--display-dim` | `#1f6b2c` | unlit bar segments, decoration only (not for text) |
| `--warn` | `#ffb000` | stale data, chip at 90% or more |
| `--fail` | `#ff6b6b` | `needs_human`, limit hit, failed job |
| `--read-bg`, `--read-text` | `#1b1e25`, `#d8dde6` | document pages (SDD, specs, logs) |
| `--link` | `#7fb2ff` | links in reading text |

**Layout.** Every page is a stack of **windows**: a `<section class="window">` with a title bar (`.titlebar`,
the window's name) and a beveled body. Pages are server-rendered HTML as before; the windows are only
markup and CSS. Windows are as wide as the page (max 1100 px) and stack on narrow screens.

The overview (`/`) has two windows. The **main window**:

| Field | Example | Source |
|---|---|---|
| Title bar | `acme/my-service · main` | config: repository, base branch |
| State glyph | `▶` running, `■` idle | lock holder |
| Timer (large digits) | `12:04`; `--:--` when idle | time since `StepStartedAt` of the active slice; JS ticks it each second |
| Marquee | `1.5 · Documents · agent · attempt 2 of 3` | the current step (§7.2); scrolls with CSS, still under `prefers-reduced-motion` |
| Small fields | `ATT 2/3` · `$7.66` | attempts and cost of the active slice |
| Usage chip | `5H 42% · 7D 10%` | §7.2, colors in §8.3 |
| Analyzer | one bar per status: pending, implementing, revising, pr_open, needs_human, merged | counts per status, as `lvl-N` of count / total slices |
| Seek bar | `9 / 14 merged` | merged slices / total slices |
| Transport row | `▶ Run` · `☰ Split -force` | §7.3 (from 1.7) |

The **playlist window** is the slice table of §7.2, styled as a playlist: one row per slice in plan order,
numbered, the active slice highlighted. Its footer reads like a playlist total: `14 slices · $23.10`. It stays
a `<table>`, so the columns of §7.2 keep their headers.

Other pages have one wide window:

| Page | Window body |
|---|---|
| `/sdd`, `/split`, `/slices/{id}` | reading panel (`--read-bg`, `--read-text`, `system-ui`, max 80 characters a line). Code blocks use the display colors. `/slices/{id}` also has the current-step panel as a small display, and Retry and Reset in a transport row. |
| `/logs`, `/logs/{name}` | `/logs` as a playlist; one log as a reading panel, transcripts as a timeline |
| `/jobs/{id}` | the output in a display panel (green on black, monospace), Cancel in a transport row |
| `/usage` | an **equalizer**: one vertical bar per usage window (`5-hour`, `7-day`, …) with its percentage and reset time under it; the spend table as a playlist (§8.3) |

**Buttons.** Transport buttons are real `<button>`s inside `<form method="post">` (§7.3): a beveled square
with a glyph **and** a visible text label. `:active` and `:focus-visible` draw them pressed (inset bevel) and
outlined. Disabled buttons are dimmed, and the display says why ("run in progress (pid 4242, started …)").

| Action | Glyph | Where |
|---|---|---|
| Run | `▶` | overview |
| Split -force | `☰` | overview, behind its confirm |
| Retry | `⟲` | `/slices/{id}` |
| Reset | `⏏` | `/slices/{id}`, behind its confirm |
| Cancel | `■` | `/jobs/{id}` |
| Check now | `↻` | `/usage`, the chip |

**Status glyphs.** Every status badge shows a glyph and its name, never color alone: `○ pending`,
`▶ implementing`, `↻ revising`, `◆ pr_open`, `⚠ needs_human`, `✓ merged`. A stalled step (§7.2) makes the
timer blink, as a paused player does, and the marquee says "stalled".

**Accessibility.** Text meets 4.5:1 contrast on its background (`--display-dim` is never used for text). The
title bars carry only `--title-text`, checked on both title colors. The other text colors (`--display-text`,
`--warn`, `--fail`, `--read-text`, `--link`) appear only on `--display-bg`, `--chrome` and `--read-bg`, and are
checked on all three. The lowest pair, `--fail` on `--chrome`, is 4.8:1. Status colors never go in a title
bar.
`@media (prefers-reduced-motion: reduce)` turns off the marquee and the blinking. Without JS the timer shows
the server's value and the page still works (§7.4).

One theme, no theme switcher. Because colors are tokens, a second theme later is a CSS-only change (§13).

## 8. Claude usage

### 8.1 Where the numbers come from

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
documented** (Q1), so `claude` parses it defensively into `domain.RateLimit`:

- Unknown fields are ignored, and so is an unknown window name. Every window found is kept, not only
  `five_hour` and `seven_day`.
- A missing field is shown as "unknown"; nothing fails.
- The raw `rate_limit_info` is kept too, so the UI can show it under "details".

`domain.CodeRequest` gets `OnRateLimit func(RateLimit)`. `Runner`, `Splitter` and `UsageProber` pass a
callback that saves through `UsageStorer` (atomic write, as for `state.json`).

### 8.2 `usage.json`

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

- `limit_hit` is written when `run` or `usage` gets a `UsageLimitError`. It is cleared by the next event whose
  window statuses are all `allowed`.
- Only these numbers and the limit message are stored. No prompt, response or credential.

### 8.3 The usage page

Two parts. **Windows**, one row per window found in `usage.json`, with a header line "observed 2 min ago"
and the **Check now** button:

| Window | Utilization | Resets |
|---|---|---|
| 5-hour | bar + `42%` | `today 23:00 (in 3 h 35 min)` |
| 7-day | bar + `10%` | `Sat 26 Dec 06:20` |

Below the windows: overage (`off (org_level_disabled)`) and the last limit hit (time and Claude's message).

**Spend by this orchestrator**, with the total in the header:

| Slice | Phase | Attempts | Cost | Output tokens | Cache read |
|---|---|---|---|---|---|
| 1.5 | implement | 3 | $7.66 | 98 098 | 17.2 M |

Where the numbers come from:

```mermaid
flowchart LR
  run["orchestrator run / split"] -- "rate_limit_event" --> store[("usage.json")]
  probe["orchestrator usage (Check now)"] -- "rate_limit_event, UsageLimitError" --> store
  store --> windows["Windows + limit hit"]
  transcripts[("logs/*-agent.jsonl")] -- "result events" --> spend["Spend table"]
```

- Times are shown in the browser's time zone. The server sends RFC 3339.
- "Observed" turns amber after 1 h and says "stale: Check now" after 5 h.
- The spend table sums the `result` events of every transcript (`total_cost_usd`, `modelUsage`), by slice and
  phase. The total matches the sum of `cost_usd` in `state.json` except for attempts that died without a
  `result`. The page says so in one line.
- **Check now** runs `orchestrator usage` as a job (§7.3). The probe uses a little of the window itself; the
  button's tooltip says so. It is disabled while a run holds the lock, because that run's events are fresh.

## 9. Security

| Threat | Control |
|---|---|
| Another machine on the network | `-addr` must be loopback (`127.0.0.1`, `::1`, `localhost`); anything else is refused at startup. |
| Another local user, or a web page in your browser, calling the API (CSRF, DNS rebinding) | **Session token**: 32 random bytes (`crypto/rand`), printed only in the start URL. The first request with `?token=` sets the cookie `orch_session` (`HttpOnly`, `SameSite=Strict`, `Path=/`) and redirects to the same URL without the token. Every request without a valid cookie gets `401`. The comparison uses `crypto/subtle`. **Host check**: the `Host` header must be the bound loopback host:port, or the request gets `421`. **POST only** for actions, and the `Origin` header, when present, must match. |
| XSS from the SDD, specs or transcripts | `html/template` everywhere. Markdown without raw HTML (§7.5). Transcript text is escaped, never rendered as markdown, except the agent's own `text` parts, which go through the same safe renderer. Header `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`. No inline scripts. Also `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`. |
| Path traversal through `/logs/{name}` or `/slices/{id}` | `filestore` opens a log only if `name` is a base name that its log-name patterns accept **and** that is in the directory listing; the joined path is checked with `filepath.IsLocal`. Spec files come from `plan.json`, validated to be under `.orchestrator/specs/`. The SDD path comes from `config.json` (`filepath.IsLocal`). `DocumentReader` opens no other path. |
| Command injection through actions | Fixed argv, no shell, the id validated against the plan (§7.3). |
| Secrets on screen | The UI never reads or shows env vars. The GitHub token lives only in the process environment. Transcripts may contain whatever the agent read in the repository: the same exposure as the files on disk today, now behind the token. |
| Resource abuse | One job at a time. At most 16 SSE streams per process. Transcripts in pages of 500 events, raw logs in 1 MiB pages. Request bodies limited to 4 KiB. |

**Trade-offs.** The token is in the start URL, so it lands in the terminal scrollback and the browser
history. It has the same reach as your user account, which can already read these files. The UI assumes the
machine is trusted, just as `run` does.

## 10. Alternatives considered

| Choice | Alternative | Why not |
|---|---|---|
| Hexagonal layout | Keep the packages by technology and add `dashboard` + `ui` beside them | It works for the UI, but the use cases would stay welded to `os/exec`, git and GitHub, and `run.go` would stay untestable without real processes. Two driving adapters (CLI, HTTP) over the same use cases is the case the hexagon is for. |
| Refactor first (0.x), UI after | UI first, refactor later | A refactor after eight UI slices moves twice the code, and the UI would be built on types that are about to change. |
| UI actions as child processes | Call `in.Runner` in a goroutine | A panic or a hung agent would take the UI down. Cancel would need context plumbing through every adapter. A cron run would be a different code path. Child processes keep the CLI the single writer, behind the existing lock. |
| SSE and polling files | WebSocket; `fsnotify` | SSE is stdlib, one-way is all we need, and a file changes at most a few times a second. `fsnotify` is a dependency with platform quirks. |
| Markdown renderer written for this tool (§7.5) | goldmark; marked.js + DOMPurify in the browser | goldmark is good, but it would be the first `require` in `go.mod`, against §1.3, for documents we write ourselves. JS libraries would have to be vendored and need a CSP exception. Our own subset is a few hundred lines, escapes by construction, and is fuzzed. When it misses some syntax, the text still shows, just unformatted. |
| Server-rendered HTML | React or Svelte SPA | A build toolchain and a second language, for a handful of pages. |
| Explicit `Step` in state | Infer the step from which log file is newest | Inference breaks on the edge cases (publishing, a killed run, a resumed session). |
| An original retro player skin, colors as CSS tokens (§7.6) | A plain dashboard look; an existing player's skin | A plain look works, but the player metaphor (playlist of slices, display of what is playing now) makes the state readable at a glance. Copying an existing skin would reuse someone else's artwork and branding. |
| stdlib `flag` in `cli` | Cobra | A dependency for seven commands; the current parser (flags after positional args) already works. |

## 11. Implementation slices

Every slice uses the `go` check. They form a chain, so each pull request builds on the merged previous one.

```mermaid
flowchart LR
  s01[0.1 domain + apperrors + ports] --> s02[0.2 driven adapters]
  s02 --> s03[0.3 services + fakes]
  s03 --> s04[0.4 cli adapter + layout docs]
  s04 --> s11[1.1 step + lock holder + command log]
  s11 --> s12[1.2 usage capture + usage command]
  s12 --> s13[1.3 BoardReader]
  s13 --> s14[1.4 httpui skeleton + overview]
  s14 --> s15[1.5 documents]
  s15 --> s16[1.6 logs + live tail]
  s16 --> s17[1.7 actions + jobs]
  s17 --> s18[1.8 usage page]
```

**Rule for 0.1–0.4: no behaviour change.** Same commands, flags, stdout/stderr text, exit codes, file
formats, branch names, prompts and PR texts. Each refactor slice keeps `go build`, `go vet`, gofmt and every
existing test green; tests move with their code. Old packages are deleted in the slice that empties them.

### 0.1 Domain, typed errors, ports

Scope: §3.2, §3.3 (without `UsageProber` and `BoardReader`), §3.4 (without `UsageStorer` and
`TranscriptParser`), §3.5. Move `task` into `internal/core/domain` (types without JSON tags; `filestore` will
own the JSON). Move the config types, presets and validation, and the reviewer filter, into the domain. Add
`pkg/apperrors`. Declare the port interfaces. The existing `orchestrator`, `store`, `agent`, `git` and
`github` packages switch to the domain types so everything still compiles and runs; they are not
restructured yet. Temporary JSON mapping types live next to the code that reads the files.

Acceptance:
- The `task` tests pass as domain tests; config validation and preset tests pass in the domain.
- `internal/core/...` imports only the standard library and `pkg/apperrors`; a test (parsing imports with
  `go/parser`) enforces it and fails with the offending import.
- The same test fails if `go.mod` has a `require` line (§1.3).
- `InvalidTransitionError` and `InvalidPlanError` keep today's message texts (tests compare strings).

### 0.2 Driven adapters

Scope: `agent` → `adapter/out/claude` (`Coder`), `git` → `adapter/out/gitcli` (`RepoManager`), `github` →
`adapter/out/githubapi` (`PullRequester`), `store` + `Workspace` + config/plan JSON + log files →
`adapter/out/filestore` (`ConfigStorer`, `PlanReader`, `StateStorer`, `Locker`, `DocumentReader`,
`LogStorer`), the check and preflight execution → `adapter/out/checkrun` (`CheckRunner`). The env filtering
moves to `internal/platform` and is used by `claude` and `checkrun`. Compile-time port assertions. The
`orchestrator` package now calls the adapters through the port interfaces.

Acceptance:
- Existing `agent`, `git`, `github` tests pass in their new packages.
- New `filestore` tests: `state.json` round trip, byte-for-byte compatible with a fixture written by the
  current code; config with unknown fields is rejected; the lock is exclusive.
- New `checkrun` tests: the checks log format is unchanged (fixture), the GitHub token and `SSH_AUTH_SOCK` are
  absent from a check command's environment.

### 0.3 Services and in-memory fakes

Scope: §4. `orchestrator` → `internal/core/service`: `Initializer`, `Splitter`, `Runner`, `Retrier`,
`Resetter`, with functional options for their ports, and `prompts.go`. In-memory fakes of every driven port in
`internal/core/service/fake_test.go` (test-only). The worked example of §4 on `Runner`. This slice may split
into 0.3a (services) and 0.3b (the `Runner` tests) if it is too large.

Acceptance (unit tests on fakes, no processes):
- `Runner`: a merged PR is recorded and its worktree removed; a closed PR moves the slice to `needs_human`; an
  interrupted `implementing` slice is resumed with its session; a new review from a reviewer triggers a
  revision and one from anyone else is ignored; `max_open_prs` stops new work; checks failing `max_attempts`
  times end in `needs_human`; a `UsageLimitError` leaves status, attempts and session unchanged; a saved
  `AgentReply` is published without running the coder again; a change under `protected_paths` is refused.
- `Splitter`: refuses without an SDD or with an existing plan (without `-force`); validates the drafted plan.
- `Retrier`/`Resetter`: status rules, and `Resetter` removes the worktree and branch through `RepoManager`.

### 0.4 CLI adapter and layout docs

Scope: `cmd/orchestrator/main.go` shrinks to `cli.Execute`. `internal/adapter/in/cli` has one file per
command, each wiring only the adapters it needs; `status` renders through the same table code as today (it
moves to `BoardReader` in 1.3). `internal/platform/logging` holds the slog setup. A `CLAUDE.md` at the root
with the build commands, the layout of §3 and the rules of §3.1. README: a "Layout" section.

Acceptance:
- `main_test.go` (interspersed flags) passes in `cli`.
- `init`, `status`, `retry` and `reset` run end to end through `cli` on temp directories (a temp git
  repository where a command needs one). `run` and `split` are covered by the service tests of 0.3.
- The output of `status` on a fixture workspace is identical to today's (golden file).

### 1.1 Current step, lock holder, command log

Scope: §5.1, §5.2, §5.3.

Acceptance:
- Domain tests: `Retry` and `Reset` clear `Step`; moving to `pr_open`, `needs_human` or `merged` clears it.
- `Runner` test on fakes, with a `CheckRunner` fake that fails once: the saved states go through `agent` →
  `checks` → `agent` → `checks` → `publishing`, and the step is cleared at the end.
- `filestore` tests: `Holder` returns `held=false` and the stale line after the writer unlocked, and
  `held=true` with the line while another file descriptor holds the lock. A `state.json` without the new
  fields still loads.

### 1.2 Usage capture and `orchestrator usage`

Scope: §5.4, §5.5, §8.1, §8.2. `domain.RateLimit`, `domain.Usage`, `CodeRequest.OnRateLimit`, the parsing in
`claude`, `UsageStorer` in `filestore`, `in.UsageProber` and its service, the `usage` command,
`agent.usage_probe_model`, the gitignore entry, a README section.

Acceptance:
- `claude` tests: an event with both windows, with an unknown extra window, with missing fields, and a
  malformed one (skipped without error).
- `UsageProber` tests on fakes: saves the usage; no event leaves the stored usage unchanged; a
  `UsageLimitError` records `limit_hit` and returns nil.
- Config accepts `usage_probe_model` and defaults it to `haiku`.

### 1.3 Read model (`BoardReader`)

Scope: §6. `in.BoardReader`, `service.Board`, `out.TranscriptParser` in `claude`, `CheckRunner.Parse`, log
name parsing in `filestore`, the spend aggregation of §8.3 (rows, no HTML). The `status` command switches to
`Snapshot` with unchanged output.

Acceptance:
- `Board` tests on fakes: no plan (`PlanErr`, no panic), invalid config (`ConfigErr`), slices in every status,
  a stalled step.
- `filestore` log-name tests: every pattern of §2, including the older `-split.json`; rejects `../x`, `a/b`,
  empty names and unknown suffixes.
- `TranscriptParser` tests: every row of the table in §6, a 2 MiB line, a truncated last line (skipped).
  Testdata is small and hand-written.
- `status` golden file from 0.4 still matches.

### 1.4 UI skeleton and overview

Scope: §7.1, §7.2 (header and `/`), §7.6 (theme), §9 in full. `httpui`, the `ui` command, embedded templates and CSS, the
security middleware, `/events/snapshot`, the overview page, read-only (no action buttons yet). `httpui` is
tested against a fake `BoardReader`.

Acceptance (`httptest`):
- Without the cookie: `401`. With `?token=`: cookie set, then redirect. Wrong token: `401`. Wrong `Host`: `421`.
- A non-loopback `-addr` is refused.
- Every response carries the CSP and the other headers of §9.
- The overview renders: the status counts, a pending slice with its "waiting on", the error of a missing plan.
- The theme of §7.6: the main window (timer, marquee, analyzer, seek bar) and the playlist window; colors only
  in `:root`; no font, image or external URL; status glyphs with their names; reduced motion respected.

### 1.5 Documents: SDD, split, slice

Scope: the markdown renderer of §7.5, and the `/sdd`, `/split` and `/slices/{id}` pages, without the logs
part (only links). No new dependency. This slice may split into 1.5a (renderer) and 1.5b (pages).

Acceptance:
- Markdown table tests for every row of the table in §7.5, including nested lists, a table with escaped
  pipes and inline code, and a fenced block inside a list item.
- Safety tests: `<script>`, `<img onerror=…>`, raw HTML blocks and HTML inside a table cell all come out
  escaped; `javascript:`, `JaVaScRiPt:`, ` javascript:` (leading space) and `data:` links are plain text; a
  relative link is plain text.
- A Go fuzz test (`FuzzRender`, stdlib `testing.F`) checks three things on random input: no panic; the output
  has no `<script`, no `on…=` attribute, and no `href` outside the allowed schemes; it returns within a time
  bound. The seed corpus is the hand-written cases above.
- A golden test renders `docs/ui-sdd.md` itself, so the renderer covers the tool's own design document.
- `/slices/{id}` for an unknown id: `404` (from `NotFoundError`). A plan whose spec points outside `specs/`
  shows the validation error and opens nothing.

### 1.6 Logs and live tail

Scope: `/logs`, `/logs/{name}`, the attempt groups on `/slices/{id}`, the current-step panel (§7.2), and
`/events/logs/{name}` (§7.4).

Acceptance:
- Path traversal attempts on `/logs/{name}` (`..%2f`, absolute paths, names outside the listing) get `404`.
- Live tail: append lines to a transcript while a test client reads the SSE stream; it receives each complete
  line once, and a half-written line only after it is completed.
- Pagination of a transcript with 1 200 events.

### 1.7 Actions and jobs

Scope: §7.3, `/jobs/{id}`, `/events/jobs/{id}`, the buttons, the confirm dialogs, Cancel, shutdown.

Acceptance:
- The job runner, with a fake executable injected through its options: argv is exactly as in §7.3; a second
  job gets `409`; Cancel sends `SIGTERM` to the process group; exit code and output are captured.
- An action whose id is not in the plan gets `400`, without exec.
- With the lock held by another process, the buttons render disabled and `POST` gets `409`.
- POST without a matching `Origin`: `403`.
- Buttons are transport buttons (§7.6): glyph and text label, pressed and disabled styles.

### 1.8 Usage page

Scope: §8.3, the header chip with its colors, Check now through the job runner.

Acceptance:
- Rendering tests for a fresh usage, a stale one, none ("no data yet: Check now"), one with `limit_hit`, and
  one with an unknown window.
- The spend table sums a fixture of transcripts correctly, and notes attempts without a `result`.
- Check now is disabled while the lock is held.
- The windows render as the equalizer of §7.6, with `lvl-N` classes matching the percentages.

## 12. Open questions

| Id | Question | How the slices stay unblocked |
|---|---|---|
| Q1 | `rate_limit_event` is not documented and may change. Is there a supported way to read plan usage headless? | Defensive parsing (§8.1), behind `domain.RateLimit`; another source only changes `claude`. |
| Q2 | Diagrams in this project are Mermaid, never ASCII art, so the UI should show them. Rendering in the browser needs `mermaid.min.js` (about 3 MB of third-party JS), which §1.3 rules out unless an exception is written down. | v1 shows a Mermaid block as code, with a link "view rendered on GitHub" to the same file on the base branch (GitHub renders Mermaid). No dependency. Rendering in the UI waits for a decision on that exception. |
| Q3 | Does the probe emit `rate_limit_event` on every call, or only when the numbers change? | If 1.2 finds a trivial call emits none, `usage` says "no fresh data" and the UI shows the last observation. |
| Q4 | Should Run be blocked when the 5-hour window is above some threshold? | Out of scope. With `UsageStorer` it is a small change in `Runner` later. |

## 13. Later (not in these slices)

- An auto-run toggle in the UI (run, wait N minutes, run again), so cron is not needed.
- Several repositories in one UI.
- Diff view of a slice's worktree before publishing.
- Notifications (desktop or Slack) on `needs_human` and on `pr_open`.
- Other coding agents behind `out.Coder`.
- A second theme (a light one, for example) and a switcher. The tokens of §7.6 make it a CSS-only change.
