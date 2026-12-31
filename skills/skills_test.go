package skills_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/home"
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
		"Never change job or ticket state except through `rotor job` and `rotor ticket`",
		"## `rotor: failed <NNNNN>`", "## `rotor: job-done <job>`", "## Comments", "AGENTS.md",
		"rotor installs and updates this skill, so local edits are overwritten", "project-specific rules in the project's `AGENTS.md`",
		"rotor job ls", "rotor job show", "rotor job log", "rotor job answer", "rotor job ready",
		"rotor job fail", "rotor job merge", "rotor ticket ls",
		"| `rotor job park <NNNNN>` | ready or failed → draft for a job rotor never dispatched: hold it without failing it, or take back one failed to hold it |",
		"`rotor job tell` is the way to steer a running job", "rotor job tell <NNNNN> \"<message>\"", "rotor ticket show", "rotor doctor",
		"Rotor-Ticket", "kind: inbox",
		"## `rotor: concern <id>`", "rotor concern ls",
		"## `rotor: stalled <NNNNN>`", "stall_after", "gh pr view", "gh pr checks", "don't change state or touch the PR yourself", "rotor concern resolve",
		"## `rotor: cancelled <NNNNN>`", "spent no worker attempt", "`checks cancelled:`",
		"## `rotor: ship-failed <repo> <sha>`", "## `rotor: deliver-failed <repo> <sha>`", "rotor ship status --repo <repo>",
		"Never rebuild, deliver or edit the ship record yourself", "Retries continue on their own.",
		"## `rotor: needs-input <NNNNN>`", "Don't answer on your own", "rotor job answer",
		"## Anything you notice", "rotor concern \"<title>\" --body-file", "rotor-planner", "planner tab",
		"mgmt writes concerns, the planner writes jobs",
		"(spike, <n> proposals) - <conclusion> - see $ROTOR_JOBS/<job>/report.md", "`$ROTOR_JOBS/../state/`", "the report is ready",
		"its proposals wait for", "You never draft, close or reopen a", "`rotor proposal ls`",
		// job-done: workers record their own conventions; mgmt adds recurring gotchas to a standing PR.
		"in the job's own PR", "two or more jobs", "`docs/agents-md`", "its own worktree",
		"gh pr list --head docs/agents-md", "`docs: conventions learned from jobs`", "origin/<default>",
		"merge it into the branch", "never rebase, never force-push", "with the PR link", "nothing recurred",
		// The PR stage is merging; "review" is the code review stage's word.
		"stalled in merging", "accept a merging job", "The job is in merging", "squash and push, per config",
		// Code review: what it is, the report, and that only the person waives.
		"### `rotor: failed <NNNNN> at review`", "**Code review** is the stage between grading and merging",
		"`state/reports/<NNNNN>.json`", "`blocking` ones", "`rejected` ones", "max_review_rounds",
		"write the human a short recommendation, or retry", "a waive, with your reasoning",
		"**mgmt never runs `rotor job waive`; only the person does.**", "`rotor job waive <NNNNN> --reason \"<why>\"`",
		// Goals: what mgmt may do, and the failures an abandoned goal causes.
		"## `rotor: goal-<event> <slug>`", "**mgmt never raises a budget or accepts a goal.**", "rotor goal note <slug>",
		"rotor goal pause <slug> --reason", "rotor goal status <slug>", "detail `goal abandoned`", "Fold those jobs into one short note",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
	// mgmt no longer shapes jobs: that is the planner's.
	// mgmt no longer shows an AGENTS.md diff and waits for approval: the standing PR is the review.
	for _, gone := range []string{"/to-spec", "/to-tickets", "Group its tickets into\nreal features with the human", "Show the diff and wait", "unless the human approves", "in review",
		"concern inbox for the planner"} {
		if strings.Contains(body, gone) {
			t.Errorf("SKILL.md still has %q", gone)
		}
	}
}

func TestDirectorSkill(t *testing.T) {
	body := parse(t, skills.Director, skills.DirectorName)
	for _, want := range []string{
		"rotor installs and updates this skill, so local edits are overwritten", "project-specific rules in the project's `AGENTS.md`",
		"## The one rule", "**Act only through `rotor` commands.**", "never touch jobs you didn't create",
		"## Read first", "acknowledge each one by id in your result", "`rotor goal status <slug> --json`",
		"## Deciding", "queue_depth", "rotor-planner skill", "`rotor job retry <NNNNN>`", "--fresh",
		"`rotor job supersede <NNNNN> --by <NNNNN>[,<NNNNN>...]`", "name it in your result's `checkpoint`", "`idle`",
		"## Writing jobs", "`rotor job new --kind <kind> --slug <slug> --title \"<title>\"`", "`rotor job ready <NNNNN>`",
		"`rotor job relate <yours> --blocked-by|--merges-after <NNNNN>`", "`rotor concern \"<title>\" --body-file <file>`",
		"## What you can't do", "You can't waive review, raise the budget, accept, pause, resume or abandon the goal",
		"## Done", "`rotor goal done <slug> --summary \"<why>\"`", "`done: confirm`", "`done: director`",
		"## notes.md", "`Phase:` line first", "## Result", "`$ROTOR_RESULT`", "\"checkpoint\"",
		"a second unusable result holds the goal (`tick-failed`)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
	// A tick never moves its goal itself: no checkpoint command exists.
	if strings.Contains(body, "rotor goal checkpoint") {
		t.Error("SKILL.md names rotor goal checkpoint")
	}
}

func TestPlannerSkill(t *testing.T) {
	body := parse(t, skills.Planner, skills.PlannerName)
	for _, want := range []string{
		"Never change job or ticket state except through `rotor job` and `rotor ticket`",
		"mgmt writes concerns, the planner writes jobs", "rotor-mgmt",
		"rotor installs and updates this skill, so local edits are overwritten", "project-specific rules in the project's `AGENTS.md`",
		"run `rotor job park <NNNNN>` and it is a draft again; never fail it to hold it.",
		"| ready or failed → draft, with its ready tickets, for a job rotor never dispatched |",
		"A failed job rotor never dispatched is parked the same way.", "Park also takes a failed job rotor never dispatched",
		"park it with `rotor job park <NNNNN>`, never `rotor job fail`", "that is an ordinary ready, not a retry",
		"## Shaping", "## Writing a feature", "## Sizing", "## touches", "## Editing", "## Concerns", "## Readying",
		"`$ROTOR_JOBS/<slug>-<NNNNN>/`", "status: draft", "blocked_by", "touches", "type: fix", "breaking: true",
		"issues/<NN>-<slug>.md", "**What to build:**", "**Acceptance criteria:**",
		"rotor job ls", "rotor job show", "rotor job ready", "rotor ticket ls", "rotor ticket show",
		"rotor ticket ready", "rotor concern ls", "rotor concern resolve",
		"`rotor job new --kind <kind> --slug <slug> --title \"<title>\"`", "Never pick a serial yourself", "`$ROTOR_JOBS` is outside the repository", "cut from `<remote>/<default>`, fetched just before",
		"run `rotor job ready <NNNNN>` straight away", "the human said it is draft work",
		"the planner never edits state fields",
		"## Writing a bug", "kind: bug", "## Reproduction", "a test can show it", "`Rotor-Ticket: <NNNNN>`",
		"A concern that is a bug", "## Writing a chore", "kind: chore", "becomes a `kind: chore`",
		"## Writing a spike", "kind: spike", "## Questions", "a question to answer, not a change to make",
		"questions, not tickets", "Its follow-ups arrive as proposals of the done spike, not as concerns", "report.md", "becomes a `kind: spike`",
		"## Proposals", "rotor proposal ls", "rotor proposal draft <NNNNN>/P<n>", "rotor proposal close <NNNNN>/P<n>", "rotor proposal reopen",
		"some, all or none", "`\"won't do: <reason>\"`", "`rotor job shape <NNNNN>` on a done spike",
		// Pointers: the worker starts from the planner's reading, and the tests that pin the change.
		"**Where to look:**", "## Where to look", "`path:line`", "grep for the tests that assert",
		// "Create a ticket": the human's word for a job.
		"create, file, add or write a ticket", "## When the human asks for a ticket",
		"nothing dispatches a ticket alone", "a ticketless `bug`", "write a follow-up job instead (as in **Editing**)",
		"A small, fully stated request", "Never open GitHub issues",
		// Projects of several repos.
		"## Projects of several repos", "one repo per job", "`repo: <name>`", "split it into one job per repo",
		"Jobs in different repos never overlap",
		// Shared paths.
		"shared paths never hold a job", "suggest the human add it to `shared_touches`",
		// A shaping session belongs to one draft job.
		"A shaping session (`rotor job shape <NNNNN>`, board key `B`) works one draft job only", "rotor job shape",
		// Tracker refs.
		"Fill `refs` and `closes` when the human names an external issue",
		"`refs` on all but the last job and `closes` on it",
		"Use `merges_after: [\"<NNNNN>\"]` rather than `blocked_by` when the downstream change can be written and reviewed before the upstream one merges",
		// Goals: written with rotor goal new, started only by a person.
		"## Writing a goal", "`rotor goal new <slug> --title \"<title>\"`", "`rotor goal shape <slug>`",
		"`done_when`", "`measure`", "`budget`", "Never write `status` or `hold`",
		"**Only a person starts a goal (`rotor goal start`); never run it, even when the goal is agreed.**",
		"`rotor goal status <slug>`", "`rotor goal note <slug> \"<text>\"`",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("SKILL.md lacks %q", want)
		}
	}
	// A spike's follow-ups are proposals now, not concerns.
	for _, gone := range []string{"follow-ups arrive as concerns", "raises each follow-up it recommends with", "Concerns a spike raised are its follow-ups"} {
		if strings.Contains(body, gone) {
			t.Errorf("SKILL.md still has %q", gone)
		}
	}
}

// The planner's description, which decides when Claude loads the skill, names the requests that
// mean a job: the human's "ticket", "issue" and "bug".
func TestPlannerSkillDescription(t *testing.T) {
	parse(t, skills.Planner, skills.PlannerName)
	var fm struct {
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(bytes.SplitN(skills.Planner, []byte("---\n"), 3)[1], &fm); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"create, file, add or write a ticket", "ticket", "issue", "bug"} {
		if !strings.Contains(fm.Description, want) {
			t.Errorf("description lacks %q: %s", want, fm.Description)
		}
	}
}

// The mgmt description, which decides when Claude loads the skill, names every escalation line.
func TestMgmtSkillDescription(t *testing.T) {
	parse(t, skills.Mgmt, skills.MgmtName)
	var fm struct {
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(bytes.SplitN(skills.Mgmt, []byte("---\n"), 3)[1], &fm); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"'rotor: failed'", "'rotor: job-done'", "'rotor: stalled'", "'rotor: cancelled'",
		"'rotor: ship-failed'", "'rotor: deliver-failed'", "'rotor: needs-input'", "'rotor: concern'", "'rotor: limited'", "'rotor: goal-'"} {
		if !strings.Contains(fm.Description, want) {
			t.Errorf("description lacks %q: %s", want, fm.Description)
		}
	}
}

// The repository's own project skills are symlinks to the embedded files.
func TestProjectSkillsLinkEmbedded(t *testing.T) {
	for name, embedded := range map[string][]byte{skills.MgmtName: skills.Mgmt, skills.PlannerName: skills.Planner, skills.DirectorName: skills.Director} {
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
	for _, e := range []escalate.Escalation{{Event: escalate.Failed, Subject: "<NNNNN>"}, {Event: escalate.JobDone, Subject: "<job>"},
		{Event: escalate.Concern, Subject: "<id>"}, {Event: escalate.Stalled, Subject: "<NNNNN>"},
		{Event: escalate.NeedsInput, Subject: "<NNNNN>"},
		{Event: escalate.Limited, Subject: "limit", RateLimitType: "<type>"}, {Event: escalate.Limited, Subject: "auth"},
		{Event: escalate.Limited, Subject: "poisoned", Job: "<NNNNN>", Agent: "worker w1 of <NNNNN>"},
		{Event: escalate.Failed, Subject: "<NNNNN>", Stage: "review", Report: "/data/state/reports/<NNNNN>.json"},
	} {
		head, _, _ := strings.Cut(e.Line(), " - ")
		if !bytes.Contains(skills.Mgmt, []byte("## `"+head+"`")) {
			t.Errorf("SKILL.md has no section for %q", head)
		}
	}
	// Goal lines are rows of the goal section's table.
	goalLines := []escalate.Escalation{{Event: escalate.GoalBudgetWarn, Subject: "<slug>", Reason: "<reason>"},
		{Event: escalate.GoalConfirm, Subject: "<slug>"}, {Event: escalate.GoalMeasureBroken, Subject: "<slug>", Reason: "<reason>"}}
	for _, h := range goal.Holds {
		if h != goal.HoldPaused {
			goalLines = append(goalLines, escalate.Escalation{Event: escalate.GoalHold(h), Subject: "<slug>", Reason: "<reason>"})
		}
	}
	for _, e := range goalLines {
		head, _, _ := strings.Cut(e.Line(), " - ")
		if !bytes.Contains(skills.Mgmt, []byte("| `"+head+"` |")) {
			t.Errorf("SKILL.md's goal table has no row for %q", head)
		}
	}
}

// The skills find jobs at $ROTOR_JOBS and state beside it: neither names the directories rotor
// kept in the main checkout before (rotor migrate moves them).
func TestSkillsNameNoLegacyPaths(t *testing.T) {
	for name, md := range map[string][]byte{skills.MgmtName: skills.Mgmt, skills.PlannerName: skills.Planner, skills.DirectorName: skills.Director} {
		for _, gone := range []string{home.LegacyJobs, home.LegacyState + "/"} {
			if bytes.Contains(md, []byte(gone)) {
				t.Errorf("%s names %s", name, gone)
			}
		}
	}
}
