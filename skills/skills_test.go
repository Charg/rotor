package skills_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/skills"
)

// parse checks a skill's frontmatter names it and has a description, and returns its body.
func parse(t *testing.T, skill []byte, name string) string {
	t.Helper()
	parts := bytes.SplitN(skill, []byte("---\n"), 3)
	if len(parts) != 3 || len(parts[0]) != 0 {
		t.Fatalf("%s: SKILL.md doesn't start with YAML frontmatter", name)
	}
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(parts[1], &fm); err != nil {
		t.Fatal(err)
	}
	if fm.Name != name || fm.Description == "" {
		t.Errorf("%s: frontmatter %+v", name, fm)
	}
	return string(parts[2])
}

func TestMgmtSkill(t *testing.T) {
	body := parse(t, skills.Mgmt, skills.MgmtName)
	for _, want := range []string{
		"Never change feature or ticket state except through `rotor feature` and `rotor ticket`",
		"## `rotor: failed <NNNNN>`", "## `rotor: feature-done <feature>`", "## Comments", "AGENTS.md",
		"rotor feature ls", "rotor feature show", "rotor feature log", "rotor feature answer", "rotor feature ready",
		"rotor feature fail", "rotor feature merge", "rotor ticket ls", "rotor ticket show", "rotor doctor",
		"Rotor-Ticket", "kind: inbox",
		"## `rotor: concern <id>`", "rotor concern ls",
		"## `rotor: stalled <NNNNN>`", "stall_after", "gh pr view", "gh pr checks", "don't change state or touch the PR yourself", "rotor concern resolve",
		"## Anything you notice", "rotor concern \"<title>\" --body-file", "rotor-planner", "planner tab",
		"mgmt writes concerns, the planner writes features",
		"(spike) - see .scratch/<feature>/report.md", "the report is ready", "concern inbox for the planner",
		// feature-done: workers record their own conventions; mgmt adds recurring gotchas to a standing PR.
		"in the feature's own PR", "two or more features", "`docs/agents-md`", "its own worktree",
		"gh pr list --head docs/agents-md", "`docs: conventions learned from features`", "origin/<default>",
		"merge it into the branch", "never rebase, never force-push", "with the PR link", "nothing recurred",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
	// mgmt no longer shapes features: that is the planner's.
	// mgmt no longer shows an AGENTS.md diff and waits for approval: the standing PR is the review.
	for _, gone := range []string{"/to-spec", "/to-tickets", "Group its tickets into\nreal features with the human", "Show the diff and wait", "unless the human approves"} {
		if strings.Contains(body, gone) {
			t.Errorf("SKILL.md still has %q", gone)
		}
	}
}

func TestPlannerSkill(t *testing.T) {
	body := parse(t, skills.Planner, skills.PlannerName)
	for _, want := range []string{
		"Never change feature or ticket state except through `rotor feature` and `rotor ticket`",
		"mgmt writes concerns, the planner writes features", "rotor-mgmt",
		"## Shaping", "## Writing a feature", "## Sizing", "## touches", "## Editing", "## Concerns", "## Readying",
		".scratch/<slug>-<NNNNN>/", "status: draft", "blocked_by", "touches", "type: fix", "breaking: true",
		"issues/<NN>-<slug>.md", "**What to build:**", "**Acceptance criteria:**",
		"rotor feature ls", "rotor feature show", "rotor feature ready", "rotor ticket ls", "rotor ticket show",
		"rotor ticket ready", "rotor concern ls", "rotor concern resolve",
		"`.scratch/` is gitignored", "cut from `<remote>/<default>`, fetched just before",
		"run `rotor feature ready <NNNNN>` straight away", "the human said it is draft work",
		"the planner never edits state fields",
		"## Writing a bug", "kind: bug", "## Reproduction", "a test can show it", "`Rotor-Ticket: <NNNNN>`",
		"A concern that is a bug", "## Writing a chore", "kind: chore", "becomes a `kind: chore`",
		"## Writing a spike", "kind: spike", "## Questions", "a question to answer, not a change to make",
		"questions, not tickets", "follow-ups arrive as concerns", "report.md", "becomes a `kind: spike`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
}

// The repository's own project skills are symlinks to the embedded files.
func TestProjectSkillsLinkEmbedded(t *testing.T) {
	for name, embedded := range map[string][]byte{skills.MgmtName: skills.Mgmt, skills.PlannerName: skills.Planner} {
		dir := filepath.Join("..", ".claude", "skills", name)
		target, err := os.Readlink(dir)
		if err != nil {
			t.Errorf("%s: %v", dir, err)
			continue
		}
		if want := filepath.Join("..", "..", "skills", name); target != want {
			t.Errorf("%s -> %s, want %s", dir, target, want)
		}
		got, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if err != nil || !bytes.Equal(got, embedded) {
			t.Errorf("%s/SKILL.md differs from the embedded skill: %v", dir, err)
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
