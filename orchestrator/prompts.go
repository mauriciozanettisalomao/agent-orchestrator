package orchestrator

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

func splitPrompt(cfg domain.Config, notes string) string {
	checkNames := make([]string, 0, len(cfg.Checks))
	for name, cmds := range cfg.Checks {
		checkNames = append(checkNames, fmt.Sprintf("- `%s`: %s", name, strings.Join(cmds, " && ")))
	}
	slices.Sort(checkNames)

	var b strings.Builder
	fmt.Fprintf(&b, `You are planning the implementation of the design document %s in this repository.
A coding agent will implement your slices one at a time, one pull request each, and a human reviews every pull request.

Read the whole document first. Then write the plan files described below. Do not write any other file.

How to slice:
- If the document already defines implementation slices or phases, follow them and keep their ids.
- Include only work that is code or configuration in this repository. Leave out meetings, reviews,
  decisions, production cutovers, and work owned by other teams.
- Each slice must fit one reviewable pull request (roughly under 1500 changed lines, generated code aside).
  Split bigger slices into a, b, c… and keep the dependencies between them.
- When a slice depends on an open question that is not answered, the slice codes against an interface with
  a stub or fake and leaves a TODO naming the question. Never invent the answer.

Write one spec per slice to .orchestrator/specs/<id>.md with these sections:
  # <id> <title>
  ## Context          (why this slice exists, what came before it)
  ## Scope            (what to build, concretely: packages, types, commands, files)
  ## Out of scope     (what a later slice does)
  ## Design references (section numbers of %s to read)
  ## Acceptance criteria (testable statements; the tests the slice must add)
  ## Open questions   (the question ids it touches and how the slice stays unblocked)

Then write .orchestrator/plan.json:
{"tasks": [{"id": "0.1a", "title": "Skeleton and CI", "spec": ".orchestrator/specs/0.1a.md", "depends_on": [], "checks": ["go"]}]}
Rules for plan.json:
- ids match [A-Za-z0-9][A-Za-z0-9._-]*
- tasks are in an order where every depends_on entry names a task listed earlier
- "checks" names only checks from this list, and only checks that will pass once the slice is done
  (for example, do not name a check for files that a later slice creates):
%s
`, cfg.SDD, cfg.SDD, strings.Join(checkNames, "\n"))
	if strings.TrimSpace(notes) != "" {
		fmt.Fprintf(&b, "\nGuidance from the repository owner (it overrides the document where they disagree):\n%s\n", notes)
	}
	b.WriteString("\nWhen you are done, reply with a short list of the slices and anything in the document you found ambiguous.\n")
	return b.String()
}

func checkCommands(cfg domain.Config, spec domain.Spec) string {
	var lines []string
	for _, name := range spec.Checks {
		for _, cmd := range cfg.Checks[name] {
			lines = append(lines, "  "+cmd)
		}
	}
	return strings.Join(lines, "\n")
}

// toolRules keeps the agent inside its allowlist: a denied call is wasted work,
// and nobody is there to approve one or answer a question. The config's tool
// hints (language-specific) follow the generic rules.
func toolRules(cfg domain.Config) string {
	lines := []string{
		"- Run each command in its own Bash call, exactly as written: no &&, ;, |, $(...) or redirects.",
		"  Calls outside the allowlist are denied, and nobody can approve them.",
		"- Read and search files with the Read, Glob and Grep tools, not with shell commands.",
	}
	for _, hint := range cfg.Agent.ToolHints {
		if hint = strings.TrimSpace(hint); hint != "" {
			lines = append(lines, "- "+hint)
		}
	}
	lines = append(lines,
		"- Nobody answers questions during the run. Where the spec leaves a choice open, decide,",
		"  and explain the decision in your reply.",
	)
	return strings.Join(lines, "\n")
}

// designRef points the agent at the design document, when the config names one.
func designRef(cfg domain.Config) string {
	if cfg.SDD == "" {
		return ""
	}
	return fmt.Sprintf("\nThe full design is in %s. Read the sections the spec references before you start.\n", cfg.SDD)
}

const prDescriptionAsk = `When you are done, reply with only the pull request description in Markdown:
## Summary, ## Decisions (choices the spec left open, and why), ## Open questions and TODOs, ## How to test.`

func implementPrompt(cfg domain.Config, spec domain.Spec, specText string) string {
	return fmt.Sprintf(`You are implementing slice %s (%s) in this repository.

The slice spec:
<spec>
%s
</spec>
%s
Rules:
- Build only this slice's scope. Follow the conventions in CLAUDE.md and the existing code.
- Add the tests the acceptance criteria ask for.
- Do not commit, push, or create branches: the orchestrator does that.
- Do not change anything under .orchestrator/.
- This directory may hold partial work from an earlier attempt. Continue from it.
%s
- After you finish, the orchestrator runs these commands and rejects the work if any fails.
  Run them yourself first:
%s

%s`, spec.ID, spec.Title, specText, designRef(cfg), toolRules(cfg), checkCommands(cfg, spec), prDescriptionAsk)
}

const reviseReplyAsk = `When you are done, reply with only a short Markdown list: each review point and what you did about it.
It is posted as a comment on the pull request.`

// replyAsk is what the agent's final message must be in each phase.
func replyAsk(phase string) string {
	if phase == phaseRevise {
		return reviseReplyAsk
	}
	return prDescriptionAsk
}

func fixPrompt(report, phase string) string {
	return fmt.Sprintf(`The orchestrator ran the checks and they failed. The end of the output:
<check-output>
%s
</check-output>
Fix the cause, not the test. Run the checks again yourself.

%s`, report, replyAsk(phase))
}

func continuePrompt(phase string) string {
	return fmt.Sprintf(`Your previous turn was cut off (an error or a restart). Continue the same task:
look at the current state of the files, finish the work, and run the checks yourself.

%s`, replyAsk(phase))
}

func revisePrompt(cfg domain.Config, spec domain.Spec, specText string, prNumber int, fb domain.Feedback) string {
	return fmt.Sprintf(`You are revising slice %s (%s) after review of pull request #%d.

The slice spec:
<spec>
%s
</spec>

The reviewer's feedback:
<review>
%s
</review>

Address every point. If you disagree with a point, leave the code as it is and explain why in your reply.
Do not commit or push, and do not change anything under .orchestrator/.
%s
After you finish, the orchestrator runs these commands and rejects the work if any fails. Run them yourself first:
%s

%s`, spec.ID, spec.Title, prNumber, specText, fb.Markdown(), toolRules(cfg), checkCommands(cfg, spec), reviseReplyAsk)
}

func prBody(spec domain.Spec, st *domain.State, description string) string {
	const max = 60000 // GitHub's limit is 65536 characters
	if len(description) > max {
		description = description[:max] + "\n\n…(truncated)"
	}
	if strings.TrimSpace(description) == "" {
		description = "_The agent returned no description._"
	}
	return fmt.Sprintf(`%s

---
Slice `+"`%s`"+` · spec `+"`%s`"+` · checks passed: %s · agent cost so far: $%.2f

🤖 Generated with [Claude Code](https://claude.com/claude-code) by agent-orchestrator`,
		description, spec.ID, spec.SpecFile, "`"+strings.Join(spec.Checks, "`, `")+"`", st.CostUSD)
}
