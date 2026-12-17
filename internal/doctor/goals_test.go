package doctor_test

import (
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/testutil"
)

func writeGoal(t *testing.T, data, slug, status, weight string) {
	t.Helper()
	testutil.WriteFile(t, data, "goals/"+slug+"/goal.md",
		"---\nstatus: "+status+"\ndone_when: x\nbudget:\n  total: 10\nweight: "+weight+"\n---\n\n# "+slug+" - G\n")
}

func TestCheckGoalShares(t *testing.T) {
	data := t.TempDir()
	cfg := config.Config{Data: data, MaxWorkers: 2, AdhocWeight: 1}
	if r := doctor.CheckGoalShares(cfg); r.Name != "goal shares" || r.Level != doctor.Pass || r.Detail != "no running goals" {
		t.Errorf("no goals: %+v", r)
	}
	writeGoal(t, data, "draft", "draft", "5")
	writeGoal(t, data, "port", "active", "1")
	if r := doctor.CheckGoalShares(cfg); r.Level != doctor.Pass || r.Detail != "2 workers: ad-hoc jobs 1 (weight 1), port 1 (weight 1)" {
		t.Errorf("one goal: %+v", r)
	}
	writeGoal(t, data, "docs", "held", "1")
	r := doctor.CheckGoalShares(cfg)
	want := "2 workers: ad-hoc jobs 1 (weight 1), docs 1 (weight 1), port 0 (weight 1); share 0, runs only on borrowed slots: port"
	if r.Level != doctor.Warn || r.Fix != doctor.GoalSharesFix || r.Detail != want {
		t.Errorf("share 0: %+v, want detail %q", r, want)
	}
}
