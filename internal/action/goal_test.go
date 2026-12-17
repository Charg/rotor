package action

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
)

func TestShapeGoalStartsThenFocuses(t *testing.T) {
	e := newShapeEnv(t)
	testutil.WriteFile(t, e.data, "goals/parser/goal.md", "---\nstatus: draft\n---\n# parser\n")
	res, err := ShapeGoal(t.Context(), e.s, "parser")
	if err != nil {
		t.Fatal(err)
	}
	if res.Focused || res.Tab == "" || res.Terminal == "" || res.Goal != "parser" {
		t.Errorf("result %+v; want a fresh session in a tab", res)
	}
	runs := e.shapers()
	if len(runs) != 1 {
		t.Fatalf("%d shaping sessions started, want 1", len(runs))
	}
	p := runs[0]
	if !slices.Equal(p.Argv, []string{"claude"}) || p.Cwd != "/src/proj" {
		t.Errorf("argv %v in %s; want the planner's command in the main checkout", p.Argv, p.Cwd)
	}
	for k, v := range map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelGoal: "parser"} {
		if p.Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, p.Labels[k], v)
		}
	}
	if _, ok := p.Labels[hc.LabelJob]; ok {
		t.Errorf("a goal's shaper carries a job label: %v", p.Labels)
	}
	for k, v := range map[string]string{role.Env: "shaper", role.ShapingGoalEnv: "parser", "ROTOR_JOBS": e.data + "/jobs"} {
		if p.Env[k] != v {
			t.Errorf("env %s = %q, want %q", k, p.Env[k], v)
		}
	}
	for _, k := range []string{"ROTOR_JOB", role.ShapingEnv} {
		if _, ok := p.Env[k]; ok {
			t.Errorf("env sets %s: %v", k, p.Env)
		}
	}
	again, err := ShapeGoal(t.Context(), e.s, "parser")
	if err != nil || !again.Focused || again.Terminal != res.Terminal {
		t.Errorf("second shape = %+v, %v; want the live one focused", again, err)
	}
	if len(e.shapers()) != 1 {
		t.Error("a second session started")
	}
	if !strings.Contains(again.String(), "focused goal parser") {
		t.Errorf("String() = %q", again.String())
	}
}

func TestShapeGoalRefuses(t *testing.T) {
	e := newShapeEnv(t)
	testutil.WriteFile(t, e.data, "goals/live/goal.md", "---\nstatus: active\ndone_when: \"x\"\n---\n# live\n")
	if _, err := ShapeGoal(t.Context(), e.s, "live"); err == nil || !strings.Contains(err.Error(), "only a draft goal is shaped") {
		t.Errorf("shape of an active goal: %v", err)
	}
	if _, err := ShapeGoal(t.Context(), e.s, "missing"); err == nil || !strings.Contains(err.Error(), "no goal missing") {
		t.Errorf("shape of a missing goal: %v", err)
	}
	if len(e.shapers()) != 0 {
		t.Error("a refused shape started a session")
	}
}

// The resumed session is the one recorded under the goal's own key.
func TestShapeGoalResumes(t *testing.T) {
	e := newShapeEnv(t)
	testutil.WriteFile(t, e.data, "goals/parser/goal.md", "---\nstatus: draft\n---\n# parser\n")
	if _, err := role.SaveShaper(e.data, role.GoalShaper("parser"), role.Record{Session: "gs1"}); err != nil {
		t.Fatal(err)
	}
	e.have = []string{"gs1"}
	e.s.Config.Planner.Resume = []string{"claude", "--resume", "{session}"}
	res, err := ShapeGoal(t.Context(), e.s, "parser")
	if err != nil || res.Resumed != "gs1" {
		t.Fatalf("shape = %+v, %v; want gs1 resumed", res, err)
	}
	if p := e.shapers()[0]; !slices.Equal(p.Argv, []string{"claude", "--resume", "gs1"}) {
		t.Errorf("argv = %v", p.Argv)
	}
}
