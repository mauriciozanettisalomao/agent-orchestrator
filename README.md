# agent-orchestrator

Turns a plan of slices into pull requests, one slice at a time. `split` drafts the plan from a design document, or you write it by hand. Claude Code (`claude -p`) writes the code; you review and merge every pull request yourself.

It works with any language: the checks it runs and the tools the agent may use come from `.orchestrator/config.json`, which `init` fills from a preset (`go`, `node`, `python`, or `none`).

It uses only the Go standard library and calls `git` and `claude` as programs. It talks to GitHub through its REST API.

## Why

A tool made for one way of working, not a general agent platform:

- **Many tasks, one reviewer.** A design becomes a plan of slices. The agent works them one at a time, one pull request each, and you review and merge every one. Nothing else.
- **Few dependencies, so security is predictable.** No third-party Go modules: `go.mod` has no `require` lines, so you are not chasing CVEs in transitive dependencies. The trusted surface is the Go standard library plus the `git` and `claude` programs already on your machine.
- **Small enough to read**, because it runs code an agent wrote, with your credentials.

The reasoning and the dependency policy are in [docs/ui-sdd.md](docs/ui-sdd.md) ("Why this exists", §1.3).

## Flow

```mermaid
flowchart LR
  init --> split["split (drafts plan.json + specs)"]
  init --> hand["you write plan.json + specs"]
  split --> review["you review, commit, push .orchestrator/"]
  hand --> review
  review --> run["run"]
  run -- "one unit of work per call" --> run
```

Each `run` does **one** thing, then exits. You can run it by hand or from cron:

1. Record pull requests that were merged (which unblocks the slices that depend on them) or closed.
2. Resume a slice that an interrupted run left half done.
3. Otherwise, address new review feedback on one open pull request.
4. Otherwise, implement the next ready slice and open its pull request.

A slice starts only after **all its dependencies are merged**. Branches are never stacked.

```mermaid
stateDiagram-v2
  [*] --> pending
  pending --> implementing
  implementing --> pr_open
  implementing --> needs_human
  pr_open --> revising: new review from a reviewer
  revising --> pr_open
  revising --> needs_human
  pr_open --> merged
  pr_open --> needs_human: closed without merging
  needs_human --> pending: retry (no PR)
  needs_human --> pr_open: retry (has PR)
  needs_human --> merged
  needs_human --> pending: reset
  pr_open --> pending: reset (worktree, branch and PR dropped)
  merged --> [*]
```

`retry` resumes from where the slice stopped. `reset` starts it over from the base branch: use it after rewriting a slice's spec, or after closing its pull request without merging. It deletes the worktree and the local branch, forgets the pull request and keeps the cost. It does not touch GitHub: close the pull request there first; the remote branch stays.

For each slice, the agent works in its own git worktree (`.orchestrator/worktrees/<id>`). After the agent, the orchestrator runs the slice's checks itself. If they fail, it sends the output back into the same Claude session, up to `max_attempts` times. Only after they pass does it commit, push and open the pull request.

If the agent writes nothing for `agent.idle_timeout_minutes` (default 15), the orchestrator treats it as hung: it stops it and resumes the same session as the next attempt. `agent.timeout_minutes` (default 60) caps a whole attempt.

If Claude's usage limit is reached, the run stops without using up an attempt and prints when the limit resets. The slice keeps its status and session, so running again after the reset resumes it; no `retry` is needed.

## Files in the target repository

| File | Owner | Committed |
|---|---|---|
| `.orchestrator/config.json` | you | yes |
| `.orchestrator/split-notes.md` | you (optional) | yes |
| `.orchestrator/plan.json`, `specs/*.md` | drafted by `split`, edited by you | yes, before `run` |
| `.orchestrator/state.json`, `logs/`, `worktrees/`, `run.lock` | orchestrator | no (gitignored) |

`plan.json` refers to checks only **by name**. The commands are in `config.json`, so a drafted plan cannot add commands of its own.

## Presets

`init -preset` writes the checks, the extra tools the agent may run, and `agent.tool_hints` (lines added to the agent's rules, such as how to read a dependency's API) for one language. Edit `config.json` afterwards to fit the repository.

| Preset | Check | Extra tools | Tool hint |
|---|---|---|---|
| `go` | `go`: `go build ./...`, `go vet ./...`, `go test ./...` | `go build`, `go test`, `go vet`, `go mod tidy`, `go get`, `gofmt`, `go version`, `go env`, `go doc` | `go doc` for a dependency's API |
| `node` | `node`: `npm ci`, `npm run build --if-present`, `npm test` | `npm ci`, `npm install`, `npm run`, `npm test`, `node --version`, `npm --version` | read `node_modules/<package>/` |
| `python` | `python`: `python -m pytest` | `python -m pytest`, `python -m pydoc`, `python --version` | `python -m pydoc` |
| `none` | none: write your own before the first `run` | none | none |

Every preset allows `Read`, `Glob`, `Grep`, `Edit`, `Write`, `git status`, `git diff`, `git log`, `ls` and `mkdir`. The `python` preset installs nothing: add the install step your project uses (for example `python -m pip install -e .`) to the check.

## Without a design document

`sdd` is optional: only `split` needs it. For a single change or a small set of tasks, write `.orchestrator/plan.json` and one spec per slice yourself:

```json
{"tasks": [{"id": "fix-retry", "title": "Retry uploads on 503", "spec": ".orchestrator/specs/fix-retry.md", "depends_on": [], "checks": ["node"]}]}
```

The spec is the agent's whole brief, so write it as you would a ticket: context, scope, what is out of scope, acceptance criteria. Commit and push both, then `run`.

## Usage

```sh
go build -o bin/orchestrator ./cmd/orchestrator

orchestrator init  -repo ../my-service -github owner/my-service -preset go -sdd design.md -reviewers your-login
orchestrator split -repo ../my-service          # drafts plan.json + specs; review them
orchestrator run   -repo ../my-service          # needs ORCHESTRATOR_GITHUB_TOKEN
orchestrator status -repo ../my-service
orchestrator retry -repo ../my-service 0.1a
orchestrator reset -repo ../my-service 1.2
```

## Reviewing

To get changes, leave a review **from a login in `reviewers`**. A comment-type review or inline comments are enough. GitHub won't let you "Request changes" on a pull request opened with your own token, so a comment-type review is what triggers a revision. The next `run` gives that review to the agent, pushes the fix, and replies with a comment. Comments from anyone else are ignored, because they could carry prompt injection. Approving does nothing; **merging** is the signal that a slice is done.

## Security

- **GitHub token**: a fine-grained token on the one repository with *Pull requests: read and write* and *Contents: read-only*. GitHub has to read both branches to open a pull request; without *Contents: read* it answers `422 not all refs are readable`. The token never needs *Contents: write*: pushes use your own git credentials (SSH or credential helper). The token is removed from the environment of the agent and the checks, and it never goes into logs or state.
- **Agent permissions**: `--permission-mode dontAsk` with the `allowed_tools` allowlist. Anything else is denied, and denials are logged. `split` can only write under `.orchestrator/`.
- **Protected paths**: the orchestrator refuses to push a change under `protected_paths` (default `.orchestrator/`).
- **Trade-off**: the checks run code the agent wrote (`go test`, `docker build`), as your user, on your machine. The tool allowlist does not change that. For stronger isolation, run the orchestrator in a container or VM that has only the repository and the Claude credentials.
- `split` and `run` assume the repository is trusted: `claude -p` skips the workspace trust dialog.

## Code

The code is moving to a hexagonal layout (see `docs/ui-sdd.md` §3; a full "Layout" section comes with that work):

- `internal/core/` is the core: `domain` (slices, state machine, plan, config, review feedback; no I/O, no JSON tags), `port/in` (one interface per use case), `port/out` (what the core needs from files, git, GitHub, the agent and the check commands) and `service` (the use cases). It imports only the standard library and `pkg/apperrors`; `internal/archtest` enforces that, and that `go.mod` has no `require` line.
- `internal/core/service` implements the use cases of `port/in`: `Initializer`, `Splitter`, `Runner`, `Retrier` and `Resetter`, plus the prompts. Each takes its ports through `With…` options and starts with a worked example. Its tests run on in-memory fakes of every driven port (`fake_test.go`): no processes, files or network.
- `pkg/apperrors` holds the typed errors callers tell apart with `errors.As` (usage limit, lock held, invalid transition, not found, invalid plan). Their texts are the ones the CLI has always printed.
- `pkg/truncate` shortens long text (`Tail` keeps the end of a command's output for error messages and fix prompts).
- `internal/adapter/out/` holds the driven adapters, one per technology, each implementing ports of `port/out` (asserted at compile time). They never import each other (`internal/archtest` enforces it):
  - `claude`: runs `claude -p` as the coding agent (stream-json parsing, idle timeout, usage limit).
  - `gitcli`: `git` as a program (worktrees, commits, pushes).
  - `githubapi`: the GitHub REST calls (pull requests, reviews, comments).
  - `filestore`: every file under `.orchestrator/` (config, plan, specs, state, run lock, logs, worktree locations) and the design document. The JSON shapes of those files live here.
  - `checkrun`: runs the check and preflight commands.
- `internal/platform/childenv` is the one list of secret environment variables (GitHub tokens, SSH agent) removed from the agent's and the checks' environment.
- `cmd/orchestrator` parses the flags, builds the adapters each command needs, passes them to its service and prints the result. `status` lives there too until it moves onto a read model.
