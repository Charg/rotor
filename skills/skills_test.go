package skills_test

import (
	"bytes"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/skills"
)

func TestMgmtSkill(t *testing.T) {
	parts := bytes.SplitN(skills.Mgmt, []byte("---\n"), 3)
	if len(parts) != 3 || len(parts[0]) != 0 {
		t.Fatal("SKILL.md doesn't start with YAML frontmatter")
	}
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(parts[1], &fm); err != nil {
		t.Fatal(err)
	}
	if fm.Name != skills.MgmtName || fm.Description == "" {
		t.Errorf("frontmatter %+v", fm)
	}
	body := string(parts[2])
	for _, want := range []string{
		"Never change feature or ticket state except through `rotor feature` and `rotor ticket`",
		"## `rotor: failed <NNNNN>`", "## `rotor: feature-done <feature>`", "## Comments", "AGENTS.md",
		"rotor feature ls", "rotor feature show", "rotor feature log", "rotor feature answer", "rotor feature ready",
		"rotor feature fail", "rotor feature merge", "rotor ticket ls", "rotor ticket show", "rotor doctor",
		"Rotor-Ticket", "kind: inbox",
		"## `rotor: concern <id>`", "rotor concern ls",
		"## `rotor: stalled <NNNNN>`", "stall_after", "gh pr view", "gh pr checks", "don't change state or touch the PR yourself", "rotor concern resolve", "/to-spec", "/to-tickets",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
}

// The skill's headings match the lines the relay sends.
func TestMgmtSkillMatchesLines(t *testing.T) {
	for _, e := range []escalate.Escalation{{Event: escalate.Failed, Subject: "<NNNNN>"}, {Event: escalate.FeatureDone, Subject: "<feature>"},
		{Event: escalate.Concern, Subject: "<id>"}, {Event: escalate.Stalled, Subject: "<NNNNN>"},
	} {
		head, _, _ := strings.Cut(e.Line(), " - ")
		if !bytes.Contains(skills.Mgmt, []byte("## `"+head+"`")) {
			t.Errorf("SKILL.md has no section for %q", head)
		}
	}
}
