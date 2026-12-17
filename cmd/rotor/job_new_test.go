package main

import (
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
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

// A director's tick readies, relates and parks the jobs it created, and is refused on its goal's
// other jobs and on failing anything.
func TestJobDirectorOwnJobs(t *testing.T) {
	repo, _ := project(t)
	noCore(t)
	data := dataDir(t, repo)
	if _, err := goal.Create(data, "port", ""); err != nil {
		t.Fatal(err)
	}
	theirs, _, err := run(t, "-C", repo, "job", "new", "--slug", "theirs")
	if err != nil {
		t.Fatal(err)
	}
	other := strings.Fields(theirs)[0]
	// A person's job of the goal.
	f, _ := job.Find(data, mustSerial(t, other))
	f.SetGoal("port")
	if err := job.WriteFile(f); err != nil {
		t.Fatal(err)
	}
	t.Setenv(role.Env, role.Director)
	t.Setenv(role.GoalEnv, "port")
	t.Setenv(role.TickEnv, "2")
	mine, _, err := run(t, "-C", repo, "job", "new", "--kind", "spike", "--slug", "mine")
	if err != nil {
		t.Fatal(err)
	}
	own := strings.Fields(mine)[0]
	for _, args := range [][]string{
		{"job", "ready", other}, {"job", "park", other}, {"job", "retry", other}, {"job", "retry", "--fresh", other},
		{"job", "relate", other, "--blocked-by", own}, {"job", "tell", other, "hi"}, {"ticket", "ready", other + "/01"},
	} {
		if _, _, err := run(t, append([]string{"-C", repo}, args...)...); err == nil || !strings.Contains(err.Error(), "only jobs it created") {
			t.Errorf("rotor %v: err = %v, want refused", args, err)
		}
	}
	if _, _, err := run(t, "-C", repo, "job", "fail", own); err == nil || !strings.Contains(err.Error(), "never fails") {
		t.Errorf("fail own: err = %v", err)
	}
	out, _, err := run(t, "-C", repo, "job", "relate", own, "--blocked-by", other)
	if err != nil || !strings.Contains(out, "blocked_by ["+other+"]") {
		t.Fatalf("relate own = %q, %v", out, err)
	}
	if out, _, err := run(t, "-C", repo, "job", "ready", own); err != nil || !strings.Contains(out, "draft → ready") {
		t.Fatalf("ready own = %q, %v", out, err)
	}
	if out, _, err := run(t, "-C", repo, "job", "park", own); err != nil || !strings.Contains(out, "ready → draft") {
		t.Fatalf("park own = %q, %v", out, err)
	}
}

// rotor job supersede: a director supersedes only its own failed jobs, with --by required.
func TestJobSupersede(t *testing.T) {
	repo, _ := project(t)
	noCore(t)
	data := dataDir(t, repo)
	if _, err := goal.Create(data, "port", ""); err != nil {
		t.Fatal(err)
	}
	theirs, _, err := run(t, "-C", repo, "job", "new", "--slug", "theirs")
	if err != nil {
		t.Fatal(err)
	}
	other := strings.Fields(theirs)[0]
	t.Setenv(role.Env, role.Director)
	t.Setenv(role.GoalEnv, "port")
	t.Setenv(role.TickEnv, "2")
	mine, _, err := run(t, "-C", repo, "job", "new", "--slug", "mine")
	if err != nil {
		t.Fatal(err)
	}
	own := strings.Fields(mine)[0]
	for _, s := range []string{other, own} {
		// A fixture: no worker ever ran, so write the status straight into the spec.
		f, _ := job.Find(data, mustSerial(t, s))
		b, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.Path, []byte(strings.Replace(string(b), "status: draft", "status: failed", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := run(t, "-C", repo, "job", "supersede", other, "--by", own); err == nil || !strings.Contains(err.Error(), "only jobs it created") {
		t.Errorf("supersede another's job: err = %v", err)
	}
	if _, _, err := run(t, "-C", repo, "job", "supersede", own); err == nil || !strings.Contains(err.Error(), "--by") {
		t.Errorf("no --by: err = %v", err)
	}
	out, _, err := run(t, "-C", repo, "job", "supersede", own, "--by", other)
	if err != nil || !strings.Contains(out, "failed → superseded (superseded by "+other+")") {
		t.Fatalf("supersede own = %q, %v", out, err)
	}
	if f, _ := job.Find(data, mustSerial(t, own)); f.Status != ticket.Superseded || len(f.SupersededBy) != 1 {
		t.Errorf("job = %s %v", f.Status, f.SupersededBy)
	}
}

func mustSerial(t *testing.T, s string) int {
	t.Helper()
	n, err := job.ParseSerial(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
