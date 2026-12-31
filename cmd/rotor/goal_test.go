package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
)

// goalProject is project() with an active goal "parser" ($100 budget), a draft goal "idea" and
// jobs 00002 (ready) and 00003 (in progress) of parser.
func goalProject(t *testing.T) (repo, data string) {
	t.Helper()
	repo, _ = project(t)
	data = dataDir(t, repo)
	testutil.WriteFile(t, data, "goals/parser/goal.md",
		"---\nstatus: active\ndone_when: \"all ported\"\nbudget:\n  total: 100\n---\n# parser - Port the parser\n")
	testutil.WriteFile(t, data, "goals/idea/goal.md", "---\nstatus: draft\ndone_when: \"x\"\n---\n# idea - An idea\n")
	testutil.WriteFile(t, data, "jobs/lexer-00002/spec.md", "---\nstatus: ready\ngoal: parser\ncreated_by: \"tick 1\"\n---\n# Lexer\n")
	testutil.WriteFile(t, data, "jobs/ast-00003/spec.md", "---\nstatus: in-progress\ngoal: parser\n---\n# AST\n")
	return repo, data
}

func goalStatus(t *testing.T, data, slug string) (goal.Status, goal.Hold) {
	t.Helper()
	g, err := goal.Load(data, slug)
	if err != nil {
		t.Fatal(err)
	}
	return g.Status, g.Hold
}

func TestGoalNew(t *testing.T) {
	repo, _ := project(t)
	out, _, err := run(t, "-C", repo, "goal", "new", "parser", "--title", "Port the parser")
	if err != nil || !strings.HasPrefix(out, "goal parser: draft, ") {
		t.Fatalf("new = %q, %v", out, err)
	}
	g, err := goal.Load(dataDir(t, repo), "parser")
	if err != nil || g.Status != goal.Draft || g.Title() != "parser - Port the parser" {
		t.Fatalf("goal = %+v, %v", g, err)
	}
	if _, _, err := run(t, "-C", repo, "goal", "new", "parser"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second new: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "goal", "new", "Not_A_Slug"); err == nil || !strings.Contains(err.Error(), "invalid goal slug") {
		t.Errorf("bad slug: %v", err)
	}
	// The planner may create a goal; mgmt and a job's worker may not.
	t.Setenv(role.Env, "planner")
	if _, _, err := run(t, "-C", repo, "goal", "new", "planned"); err != nil {
		t.Errorf("planner new: %v", err)
	}
	t.Setenv(role.Env, "mgmt")
	if _, _, err := run(t, "-C", repo, "goal", "new", "managed"); err == nil || !strings.Contains(err.Error(), "mgmt may not create a goal") {
		t.Errorf("mgmt new: %v", err)
	}
	t.Setenv(role.Env, "")
	t.Setenv(envJob, "00001")
	if _, _, err := run(t, "-C", repo, "goal", "new", "worked"); err == nil || !strings.Contains(err.Error(), "worker may not create a goal") {
		t.Errorf("worker new: %v", err)
	}
	if goal.Exists(dataDir(t, repo), "managed") || goal.Exists(dataDir(t, repo), "worked") {
		t.Error("a refused new wrote a goal")
	}
}

func TestGoalStartPauseResume(t *testing.T) {
	repo, data := goalProject(t)
	out, _, err := run(t, "-C", repo, "goal", "start", "idea")
	if err != nil || out != "goal:idea: draft → active\n" {
		t.Fatalf("start = %q, %v", out, err)
	}
	if _, _, err := run(t, "-C", repo, "goal", "start", "idea"); err == nil || !strings.Contains(err.Error(), "is active, not draft") {
		t.Errorf("second start: %v", err)
	}
	out, _, err = run(t, "-C", repo, "goal", "pause", "idea", "--reason", "lunch")
	if err != nil || out != "goal:idea: active → held\n" {
		t.Fatalf("pause = %q, %v", out, err)
	}
	if s, h := goalStatus(t, data, "idea"); s != goal.Held || h != goal.HoldPaused {
		t.Errorf("paused goal = %s %s", s, h)
	}
	out, _, err = run(t, "-C", repo, "goal", "resume", "idea")
	if err != nil || out != "goal:idea: held → active\n" {
		t.Fatalf("resume = %q, %v", out, err)
	}
	evs, err := events.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 || evs[1].Detail != "hold: paused; lunch" || evs[1].Actor != "human" {
		t.Errorf("events = %+v", evs)
	}
	// mgmt may pause.
	t.Setenv(role.Env, "mgmt")
	if _, _, err := run(t, "-C", repo, "goal", "pause", "parser"); err != nil {
		t.Errorf("mgmt pause: %v", err)
	}
}

// start, resume and budget are a person's: any agent is refused; pause refuses all but mgmt.
func TestGoalPersonOnly(t *testing.T) {
	repo, data := goalProject(t)
	testutil.WriteFile(t, data, "goals/held/goal.md", "---\nstatus: held\nhold: paused\ndone_when: \"x\"\n---\n# held\n")
	for _, env := range []struct{ k, v string }{{role.Env, "mgmt"}, {role.Env, "planner"}, {envJob, "00002"}} {
		t.Run(env.k+"="+env.v, func(t *testing.T) {
			t.Setenv(env.k, env.v)
			for _, args := range [][]string{{"start", "idea"}, {"resume", "held"}, {"budget", "parser", "500"}} {
				_, _, err := run(t, append([]string{"-C", repo, "goal"}, args...)...)
				if err == nil || !strings.Contains(err.Error(), "only a person may") {
					t.Errorf("goal %v: err = %v", args, err)
				}
			}
			_, _, err := run(t, "-C", repo, "goal", "pause", "parser")
			if env.v == "mgmt" {
				if err != nil {
					t.Errorf("mgmt pause: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "only a person or mgmt may") {
				t.Errorf("pause: err = %v", err)
			}
		})
	}
	if s, _ := goalStatus(t, data, "idea"); s != goal.Draft {
		t.Errorf("a refused start moved idea to %s", s)
	}
}

// A budget hold resumes only once the budget is above spend; until spend exists it is 0, so a $0
// budget keeps the goal held.
func TestGoalBudgetAndResume(t *testing.T) {
	repo, data := goalProject(t)
	testutil.WriteFile(t, data, "goals/broke/goal.md", "---\nstatus: held\nhold: budget\ndone_when: \"x\"\nbudget:\n  total: 0 # dollars\n---\n# broke\n")
	if _, _, err := run(t, "-C", repo, "goal", "resume", "broke"); err == nil || !strings.Contains(err.Error(), "spent $0 of $0") {
		t.Fatalf("resume over budget: %v", err)
	}
	out, _, err := run(t, "-C", repo, "goal", "budget", "broke", "$120.5")
	if err != nil || out != "goal:broke: budget: $0 → $120.50\n" {
		t.Fatalf("budget = %q, %v", out, err)
	}
	b, _ := os.ReadFile(goal.Path(data, "broke"))
	if !strings.Contains(string(b), "total: 120.5 # dollars") {
		t.Errorf("goal.md:\n%s", b)
	}
	if _, _, err := run(t, "-C", repo, "goal", "resume", "broke"); err != nil {
		t.Errorf("resume after raising the budget: %v", err)
	}
	for _, bad := range []string{"lots", "-5"} {
		if _, _, err := run(t, "-C", repo, "goal", "budget", "parser", bad); err == nil {
			t.Errorf("budget %s accepted", bad)
		}
	}
}

// done is the director's: a person running it is refused by the rules. accept, reopen and abandon
// are a person's.
func TestGoalDoneAcceptReopenAbandon(t *testing.T) {
	repo, data := goalProject(t)
	if _, _, err := run(t, "-C", repo, "goal", "done", "parser"); err == nil || !strings.Contains(err.Error(), "is for director, not human") {
		t.Errorf("done by a person: %v", err)
	}
	testutil.WriteFile(t, data, "goals/proposed/goal.md", "---\nstatus: confirm\ndone_when: \"x\"\n---\n# proposed\n")
	testutil.WriteFile(t, data, "goals/again/goal.md", "---\nstatus: confirm\ndone_when: \"x\"\n---\n# again\n")
	for _, env := range []struct{ k, v string }{{role.Env, "mgmt"}, {envJob, "00002"}} {
		t.Run(env.k, func(t *testing.T) {
			t.Setenv(env.k, env.v)
			for _, args := range [][]string{{"accept", "proposed"}, {"reopen", "again", "--note", "x"}, {"abandon", "parser"}} {
				if _, _, err := run(t, append([]string{"-C", repo, "goal"}, args...)...); err == nil || !strings.Contains(err.Error(), "only a person may") {
					t.Errorf("goal %v: err = %v", args, err)
				}
			}
		})
	}
	out, _, err := run(t, "-C", repo, "goal", "accept", "proposed")
	if err != nil || out != "goal:proposed: confirm → done\n" {
		t.Errorf("accept = %q, %v", out, err)
	}
	if _, _, err := run(t, "-C", repo, "goal", "reopen", "again"); err == nil || !strings.Contains(err.Error(), "--note") {
		t.Errorf("reopen without a note: %v", err)
	}
	out, _, err = run(t, "-C", repo, "goal", "reopen", "again", "--note", "the CLI is missing")
	if err != nil || out != "goal:again: confirm → active\n" {
		t.Errorf("reopen = %q, %v", out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(goal.Dir(data, "again"), goal.SteeringFile)); !strings.Contains(string(b), "the CLI is missing") {
		t.Errorf("steering.md:\n%s", b)
	}
	out, _, err = run(t, "-C", repo, "goal", "abandon", "parser")
	if err != nil || out != "goal:parser: active → abandoned; parked 00002\n" {
		t.Errorf("abandon = %q, %v", out, err)
	}
	if s, _ := goalStatus(t, data, "parser"); s != goal.Abandoned {
		t.Errorf("parser = %s", s)
	}
}

func TestGoalNote(t *testing.T) {
	repo, data := goalProject(t)
	for _, want := range []string{"n1", "n2"} {
		out, _, err := run(t, "-C", repo, "goal", "note", "parser", "prefer small jobs "+want)
		if err != nil || out != "goal:parser: note "+want+"\n" {
			t.Fatalf("note = %q, %v", out, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(goal.Dir(data, "parser"), goal.SteeringFile))
	if !strings.Contains(string(b), "## n2 ") || !strings.Contains(string(b), "prefer small jobs n2") {
		t.Errorf("steering.md:\n%s", b)
	}
	if _, _, err := run(t, "-C", repo, "goal", "note", "missing", "x"); err == nil {
		t.Error("noted a missing goal")
	}
}

func TestGoalStatusAndLs(t *testing.T) {
	repo, _ := goalProject(t)
	out, _, err := run(t, "-C", repo, "goal", "status", "parser")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"goal: parser", "title: parser - Port the parser", "status: active",
		"budget: $0 spent of $100", "jobs: 1 ready, 1 in-progress", "00002 ready lexer tick 1", "00003 in-progress ast"} {
		if !strings.Contains(strings.Join(fields(out), "\n"), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, err = run(t, "-C", repo, "goal", "status", "parser", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Slug string
		Goal struct {
			Status string
			Budget struct{ Total float64 }
		}
		Jobs  map[string][]struct{ ID, CreatedBy string }
		Spend *float64
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("status --json: %v\n%s", err, out)
	}
	if st.Slug != "parser" || st.Goal.Status != "active" || st.Goal.Budget.Total != 100 || st.Spend == nil || *st.Spend != 0 ||
		len(st.Jobs["ready"]) != 1 || st.Jobs["ready"][0].ID != "00002" || len(st.Jobs["in-progress"]) != 1 {
		t.Errorf("status --json = %+v\n%s", st, out)
	}
	out, _, err = run(t, "-C", repo, "goal", "ls")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"SLUG STATUS SPEND JOBS TITLE", "idea draft $0/$0 none idea - An idea",
		"parser active $0/$100 1 ready, 1 in-progress parser - Port the parser"}
	if got := fields(out); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("ls = %q, want %q", got, want)
	}
	if _, _, err := run(t, "-C", repo, "goal", "status", "missing"); err == nil {
		t.Error("status of a missing goal succeeded")
	}
}

// status shows the live spend of a goal's jobs and ticks against its budget, and resume of a
// budget hold refuses while the budget isn't above it.
func TestGoalSpendLive(t *testing.T) {
	repo, data := goalProject(t)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	opus, err := os.ReadFile("../../internal/cost/testdata/opus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, claude, "projects/-wt/w1.jsonl", string(opus))
	testutil.WriteFile(t, claude, "projects/-wt/t1.jsonl", string(opus))
	testutil.WriteFile(t, data, "goals/parser/goal.md",
		"---\nstatus: held\nhold: budget\ndone_when: \"all ported\"\nbudget:\n  total: 0.04\n---\n# parser - Port the parser\n")
	for _, ev := range []events.Event{
		{Ticket: "00003", From: "ready", To: "in-progress", Detail: "worker t1, session w1"},
		{Ticket: "00003", Detail: "grade: grader t3 for 00003, session gone"},
		{Ticket: "goal:parser", Detail: "director tick 1 t2, session t1"},
	} {
		if err := events.Append(data, ev); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := run(t, "-C", repo, "goal", "status", "parser")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"budget: $0.04 spent of $0.04 (109%; warns at 80%)",
		"spend: $0.02 on jobs (1 session), $0.02 on ticks (1 session); 1 session without a transcript"} {
		if !strings.Contains(strings.Join(fields(out), "\n"), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if _, _, err := run(t, "-C", repo, "goal", "resume", "parser"); err == nil || !strings.Contains(err.Error(), "spent $0.04 of $0.04") {
		t.Fatalf("resume over budget: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "goal", "budget", "parser", "1"); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run(t, "-C", repo, "goal", "resume", "parser"); err != nil || out != "goal:parser: held → active\n" {
		t.Errorf("resume once raised = %q, %v", out, err)
	}
}

// goal measure --run measures the goal here and appends the point; status shows the history, err
// points included.
func TestGoalMeasureRun(t *testing.T) {
	repo, data := goalProject(t)
	testutil.WriteFile(t, data, "goals/parser/goal.md",
		"---\nstatus: active\ndone_when: \"passing == total\"\nbudget:\n  total: 100\nmeasure:\n  command: |-\n    echo checking; echo 3\n---\n# parser - Port the parser\n")
	head := testutil.Git(t, repo, "rev-parse", "HEAD")
	out, _, err := run(t, "-C", repo, "goal", "measure", "--run", "parser")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "checking") || !strings.Contains(out, "measure: 3") {
		t.Errorf("--run printed:\n%s", out)
	}
	testutil.WriteFile(t, data, "goals/parser/goal.md",
		"---\nstatus: active\ndone_when: \"passing == total\"\nbudget:\n  total: 100\nmeasure:\n  command: exit 4\n---\n# parser - Port the parser\n")
	if _, _, err := run(t, "-C", repo, "goal", "measure", "--run", "parser"); err == nil || !strings.Contains(err.Error(), "exit status 4") {
		t.Errorf("--run of a crashing measure: %v", err)
	}
	pts, err := goal.Measures(data, "parser")
	if err != nil || len(pts) != 2 || pts[0].Passing != 3 || pts[0].Head != head || pts[1].Err != "exit status 4" {
		t.Fatalf("history = %+v, %v", pts, err)
	}
	out, _, err = run(t, "-C", repo, "goal", "status", "parser")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(fields(out), "\n")
	for _, want := range []string{"measure: 3 (exit 4)", "MEASURED HEAD RESULT", head[:12] + " 3", head[:12] + " err: exit status 4"} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

// status shows a measure in progress and caps the history at its last measureRows points.
func TestGoalStatusMeasuring(t *testing.T) {
	repo, data := goalProject(t)
	testutil.WriteFile(t, data, "goals/parser/goal.md",
		"---\nstatus: active\ndone_when: \"passing == total\"\nbudget:\n  total: 100\nmeasure:\n  command: echo 1\n---\n# parser - Port the parser\n")
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := range measureRows + 2 {
		if err := goal.AppendMeasure(data, "parser", goal.Point{TS: start.Add(time.Duration(i) * time.Minute), Passing: float64(i), Total: 20}); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WriteFile(t, data, "state/director/parser/measure.json",
		`{"head":"0123456789abcdef","started":"2026-12-01T11:00:00Z","terminal":"term-7"}`)
	out, _, err := run(t, "-C", repo, "goal", "status", "parser")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"measuring:", "0123456789ab since", "(terminal term-7)",
		fmt.Sprintf("measure history (last %d of %d):", measureRows, measureRows+2)} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, " 1/20") || !strings.Contains(out, " 2/20") {
		t.Errorf("history isn't the last %d points:\n%s", measureRows, out)
	}
	out, _, err = run(t, "-C", repo, "goal", "status", "--json", "parser")
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Measuring *struct {
			Head, Terminal string
		} `json:"measuring"`
		Measures []goal.Point `json:"measures"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if st.Measuring == nil || st.Measuring.Terminal != "term-7" || len(st.Measures) != measureRows+2 {
		t.Errorf("--json = %+v", st)
	}
}
