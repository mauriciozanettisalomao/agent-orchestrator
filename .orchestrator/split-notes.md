# Split notes

- Follow the slices in §10 of docs/ui-sdd.md and keep their ids (1.1 … 1.8) and the linear dependency chain.
  Split a slice into a/b only if it clearly exceeds one reviewable pull request.
- This repository is the orchestrator itself. The existing packages (`agent`, `git`, `github`, `orchestrator`,
  `store`, `task`, `cmd/orchestrator`) keep their layout; new code goes in `dashboard/` and `ui/` as §3 says.

Conventions for the generated code:
- Go 1.26. Standard library only, except `github.com/yuin/goldmark`, which only `ui` imports (slice 1.5).
- Interfaces end in -er. No `util` or `helpers` packages.
- `New…` constructors go at the end of the file, after the methods.
- Dependencies are wired by hand in `cmd/orchestrator/main.go`; no DI framework, no globals beyond constants
  and compiled regexps.
- Unit tests only: temp directories, `httptest`, and fake `claude` or child executables written as shell
  scripts (see `fakeClaude` in `agent/claude_test.go`). No network, no real `claude`, no real GitHub.
- Testdata transcripts are small and hand-written, never copied from a real log.
- The UI never writes `.orchestrator/` files; only the CLI subcommands do (§1.1 of the SDD).
- Security controls in §8 are acceptance criteria, not suggestions: each one has a test.
- Update README.md in the same slice when a command, flag, config field or file is added.
