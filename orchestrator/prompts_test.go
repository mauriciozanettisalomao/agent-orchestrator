package orchestrator

import (
	"strings"
	"testing"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
)

func TestImplementPromptDesignReference(t *testing.T) {
	spec := domain.Spec{ID: "1", Title: "First", Checks: []string{"node"}}
	cfg, _ := domain.PresetConfig("node")

	without := implementPrompt(cfg, spec, "the spec")
	if strings.Contains(without, "The full design is in") {
		t.Errorf("no sdd, but the prompt names a design document:\n%s", without)
	}

	cfg.SDD = "docs/design.md"
	with := implementPrompt(cfg, spec, "the spec")
	if !strings.Contains(with, "The full design is in docs/design.md.") {
		t.Errorf("the prompt does not name the design document:\n%s", with)
	}
}

func TestToolRulesHints(t *testing.T) {
	node, _ := domain.PresetConfig("node")
	rules := toolRules(node)
	if strings.Contains(rules, "go doc") || !strings.Contains(rules, "node_modules") {
		t.Errorf("node rules:\n%s", rules)
	}

	none, _ := domain.PresetConfig("none")
	rules = toolRules(none)
	if strings.Contains(rules, "go doc") || strings.Contains(rules, "node_modules") || strings.Contains(rules, "pydoc") {
		t.Errorf("none has language hints:\n%s", rules)
	}
	if !strings.Contains(rules, "Nobody answers questions") {
		t.Errorf("generic rule missing:\n%s", rules)
	}
}
