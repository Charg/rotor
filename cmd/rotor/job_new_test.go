package main

import (
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
)

// rotor job new prints the serial and path of a draft skeleton; a director's tick stamps its goal
// and tick, a person's job carries neither, and a worker is refused.
func TestJobNew(t *testing.T) {
	repo, _ := project(t)
	data := dataDir(t, repo)
	before, _ := os.ReadDir(data + "/jobs")
	out, _, err := run(t, "-C", repo, "job", "new", "--kind", "bug", "--slug", "fix-login", "--title", "Login fails")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		t.Fatalf("out = %q, want the serial and the path", out)
	}
	n, err := job.ParseSerial(fields[0])
	if err != nil {
		t.Fatal(err)
	}
	f, err := job.Find(data, n)
	if err != nil || f.Path != fields[1] || f.Playbook().Kind != job.KindBug || f.Goal != "" || f.CreatedBy != "" {
		t.Fatalf("job = %+v, %v", f, err)
	}

	if _, err := goal.Create(data, "port", ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv(role.Env, role.Director)
	t.Setenv(role.GoalEnv, "port")
	t.Setenv(role.TickEnv, "7")
	out, _, err = run(t, "-C", repo, "job", "new", "--slug", "split")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := job.ParseSerial(strings.Fields(out)[0])
	if m != n+1 {
		t.Errorf("second serial = %d, want %d", m, n+1)
	}
	g, err := job.Find(data, m)
	if err != nil || g.Goal != "port" || g.CreatedBy != "tick 7" {
		t.Fatalf("director's job = %+v, %v", g, err)
	}

	t.Setenv(role.TickEnv, "")
	if _, _, err := run(t, "-C", repo, "job", "new", "--slug", "x"); err == nil || !strings.Contains(err.Error(), role.TickEnv) {
		t.Errorf("director with no tick: err = %v", err)
	}
	t.Setenv(role.Env, "")
	t.Setenv(envJob, "00001")
	if _, _, err := run(t, "-C", repo, "job", "new", "--slug", "x"); err == nil || !strings.Contains(err.Error(), "worker may not create jobs") {
		t.Errorf("worker: err = %v", err)
	}
	t.Setenv(envJob, "")
	if _, _, err := run(t, "-C", repo, "job", "new", "--slug", "x", "--repo", "nope"); err == nil || !strings.Contains(err.Error(), "no repo") {
		t.Errorf("unknown repo: err = %v", err)
	}
	entries, _ := os.ReadDir(data + "/jobs")
	if len(entries) != len(before)+2 {
		t.Errorf("jobs/ has %d entries, want %d", len(entries), len(before)+2)
	}
}
