# Split notes

- Follow the slices in §11 of docs/ui-sdd.md and keep their ids (0.1 … 0.4, then 1.1 … 1.8) and the linear
  dependency chain. Split a slice into a/b only if it clearly exceeds one reviewable pull request (0.3 is the
  likely one).
- Slices 0.1–0.4 are a refactor with no behaviour change: same commands, flags, output, file formats, branch
  names, prompts and PR texts. Say so in each of their specs, and require the existing tests to move with
  their code and keep passing.
- The target layout is §3 of the SDD: `internal/core/{domain,port/in,port/out,service}`,
  `internal/adapter/{in,out}/…`, `internal/platform/`, `pkg/apperrors/`.

Conventions for the generated code:
- Go 1.26. Standard library only: `go.mod` gets no `require` line, in any slice (§1.3 of the SDD). No npm and
  no vendored JS/CSS either. If a slice seems to need a module, write it with the standard library or stop
  and say so in the PR description. Never `go get` a module.
- `internal/core/...` imports only the standard library and `pkg/apperrors`.
- Interfaces end in -er. No `util` or `helpers` packages.
- Services take their ports through functional options (`NewRunner(WithStateStorer(s), …)`), with no check
  that an option was given.
- `New…` constructors go at the end of the file, after the methods.
- Dependencies are wired by hand in each command of `internal/adapter/in/cli`; no DI framework, no globals
  beyond constants and compiled regexps.
- Every use case in `internal/core/service/` starts with a doc comment that explains it through a short
  worked example (inputs, steps, outcome), as §4 shows for `Runner`. Update it when the behaviour changes.
- Unit tests only: in-memory fakes of the ports for services, temp directories for `filestore`, `httptest`
  for `httpui`, and fake `claude`/`git`/child executables written as shell scripts (see `fakeClaude` in the
  claude adapter's tests). No network, no real `claude`, no real GitHub.
- Testdata is small and hand-written, never copied from a real log. Examples use made-up names
  (`acme/my-service`), never a real project or company.
- The UI never writes `.orchestrator/` files; only the CLI subcommands do (§1.1 of the SDD).
- Security controls in §9 are acceptance criteria, not suggestions: each one has a test.
- Diagrams in docs, specs, README and PR descriptions are Mermaid (`flowchart`, `stateDiagram-v2`,
  `sequenceDiagram`), never ASCII art. Mockups of screens are tables of fields, not drawings.
- Update README.md (and CLAUDE.md, from 0.4 on) in the same slice when a command, flag, config field, file or
  package is added.
