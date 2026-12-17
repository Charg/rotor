package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// choreProject is a repository with a bare origin and a grading chore, 00007, whose one ticket
// touches internal/foo/**. Its worktree is on branch chore, cut from origin/main, with one commit
// changing each of files. rotor.toml's verify is verify.
func choreProject(t *testing.T, verify []string, files ...string) (repo, wt string) {
	t.Helper()
	return newChoreProject(t, false, verify, files...)
}

// newChoreProject is choreProject; a ticketless chore has no ticket and declares
// touches: ["internal/foo/**"] in its spec instead, and its commit carries the bare serial.
func newChoreProject(t *testing.T, ticketless bool, verify []string, files ...string) (repo, wt string) {
	t.Helper()
	repo = testutil.GitRepo(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, repo, "init", "-q", "--bare", bare)
	testutil.Git(t, repo, "remote", "add", "origin", bare)
	testutil.Git(t, repo, "push", "-q", "origin", "main")
	testutil.Git(t, repo, "fetch", "-q", "origin")

	quoted := make([]string, len(verify))
	for i, v := range verify {
		quoted[i] = `'` + v + `'`
	}
	testutil.WriteFile(t, repo, "rotor.toml", "verify = ["+strings.Join(quoted, ", ")+"]\n")
	trailer := "00007/01"
	if ticketless {
		trailer = "00007"
		testutil.WriteFile(t, dataDir(t, repo), "jobs/deps-00007/spec.md",
			"---\nstatus: grading\nkind: chore\nbranch: chore\ntouches: [\"internal/foo/**\"]\n---\n# deps-00007 - Bump things\n")
	} else {
		testutil.WriteFile(t, dataDir(t, repo), "jobs/deps-00007/spec.md",
			"---\nstatus: grading\nkind: chore\nbranch: chore\n---\n# deps-00007 - Bump things\n")
		testutil.WriteFile(t, dataDir(t, repo), "jobs/deps-00007/issues/01-bump.md",
			"---\ntitle: Bump\nstatus: done\ntouches: [\"internal/foo/**\"]\n---\nbump\n")
	}

	wt = filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "chore", wt, "origin/main")
	for _, f := range files {
		testutil.WriteFile(t, wt, f, "changed\n")
	}
	testutil.Git(t, wt, "add", "-A")
	testutil.Git(t, wt, "commit", "-q", "-m", "chore: bump\n\nRotor-Ticket: "+trailer)
	return repo, wt
}

// gradeVerify runs rotor grade verify on 00007 in wt and returns its verdict.
func gradeVerify(t *testing.T, repo, wt string) grade.Verdict {
	t.Helper()
	t.Setenv(grade.EnvVerdict, "")
	if _, _, err := run(t, "-C", wt, "grade", "verify", "--base", "origin/main", "00007"); err != nil {
		t.Fatal(err)
	}
	v, err := grade.ReadVerdict(dataDir(t, repo), ticket.JobID(7))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestGradeVerifyAllPass(t *testing.T) {
	repo, wt := choreProject(t, []string{"true", "echo verified"}, "internal/foo/a/b.go")
	v := gradeVerify(t, repo, wt)
	if v.Verdict != grade.Satisfied || len(v.Criteria) != 3 || v.Met() != 3 {
		t.Fatalf("verdict = %+v", v)
	}
	if v.Criteria[1].Text != "`echo verified` passes" || v.Criteria[1].Evidence != "verified" {
		t.Errorf("criterion = %+v", v.Criteria[1])
	}
	if c := v.Criteria[2]; c.Text != grade.TouchesCriterion || !c.Met {
		t.Errorf("touches criterion = %+v", c)
	}
	if v.Feedback != "" {
		t.Errorf("feedback = %q", v.Feedback)
	}
}

func TestGradeVerifyFailingCommand(t *testing.T) {
	repo, wt := choreProject(t, []string{"true", "echo x; exit 3", "echo never > ran.txt"}, "internal/foo/a.go")
	v := gradeVerify(t, repo, wt)
	if v.Verdict != grade.NeedsRevision {
		t.Fatalf("verdict = %+v", v)
	}
	for _, want := range []string{"`echo x; exit 3`", "exit status 3", "x"} {
		if !strings.Contains(v.Feedback, want) {
			t.Errorf("feedback lacks %q:\n%s", want, v.Feedback)
		}
	}
	if len(v.Criteria) != 3 || v.Criteria[1].Met || !v.Criteria[2].Advisory {
		t.Errorf("criteria = %+v", v.Criteria)
	}
	if _, err := os.Stat(filepath.Join(wt, "ran.txt")); err == nil {
		t.Error("a command after the failing one ran")
	}
}

func TestGradeVerifyOutsideTouches(t *testing.T) {
	repo, wt := choreProject(t, []string{"true"}, "internal/foo/a.go", "internal/foobar/x.go")
	v := gradeVerify(t, repo, wt)
	if v.Verdict != grade.Satisfied {
		t.Fatalf("verdict = %+v", v)
	}
	c := v.Criteria[len(v.Criteria)-1]
	if c.Text != grade.TouchesCriterion || c.Met || !strings.Contains(c.Evidence, "internal/foobar/x.go") ||
		strings.Contains(c.Evidence, "internal/foo/a.go") {
		t.Errorf("touches criterion = %+v", c)
	}
	if !strings.Contains(v.Feedback, "internal/foobar/x.go") {
		t.Errorf("feedback = %q", v.Feedback)
	}
}

// A ticketless chore's changes are checked against the touches in its spec.
func TestGradeVerifyTicketlessSpecTouches(t *testing.T) {
	repo, wt := newChoreProject(t, true, []string{"true"}, "internal/foo/a.go", "internal/foobar/x.go")
	v := gradeVerify(t, repo, wt)
	if v.Verdict != grade.Satisfied {
		t.Fatalf("verdict = %+v", v)
	}
	c := v.Criteria[len(v.Criteria)-1]
	if c.Text != grade.TouchesCriterion || c.Met || !strings.Contains(c.Evidence, "internal/foobar/x.go") ||
		strings.Contains(c.Evidence, "internal/foo/a.go") {
		t.Errorf("touches criterion = %+v", c)
	}
}

func TestGradeVerifyVerdictEnv(t *testing.T) {
	repo, wt := choreProject(t, []string{"true"}, "internal/foo/a.go")
	path := filepath.Join(t.TempDir(), "v.json")
	t.Setenv(grade.EnvVerdict, path)
	if _, _, err := run(t, "-C", wt, "grade", "verify", "--base", "origin/main", "00007"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := grade.ParseVerdict(data); err != nil || v.Verdict != grade.Satisfied {
		t.Errorf("verdict = %+v, %v", v, err)
	}
	if _, err := grade.ReadVerdict(dataDir(t, repo), ticket.JobID(7)); err == nil {
		t.Error("verdict also written to the default path")
	}
}

// --landing verifies the commit checked out in a landing worktree, with no touches check, and
// writes the verdict to $ROTOR_VERDICT.
func TestGradeVerifyLanding(t *testing.T) {
	for name, tc := range map[string]struct {
		verify []string
		want   string
	}{
		"passes": {[]string{"true"}, grade.Satisfied},
		"fails":  {[]string{"echo broken on main; exit 3"}, grade.NeedsRevision},
	} {
		t.Run(name, func(t *testing.T) {
			repo, wt := choreProject(t, tc.verify, "outside/touches.go")
			landing := filepath.Join(t.TempDir(), "landing")
			testutil.Git(t, repo, "worktree", "add", "-q", "--detach", landing, testutil.Git(t, wt, "rev-parse", "HEAD"))
			path := filepath.Join(t.TempDir(), "verdict.json")
			t.Setenv(grade.EnvVerdict, path)
			if _, _, err := run(t, "-C", landing, "grade", "verify", "--landing", "00007"); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			v, err := grade.ParseVerdict(b)
			if err != nil {
				t.Fatal(err)
			}
			if v.Verdict != tc.want || !strings.Contains(v.Criteria[0].Text, tc.verify[0]) {
				t.Fatalf("verdict = %+v, want %s on the command", v, tc.want)
			}
			if strings.Contains(v.Feedback, "outside touches") {
				t.Fatalf("a landing has no touches check: %q", v.Feedback)
			}
			if tc.want == grade.NeedsRevision && !strings.Contains(v.Feedback, "broken on main") {
				t.Fatalf("feedback lacks the command's tail: %q", v.Feedback)
			}
		})
	}
	t.Run("needs the verdict path", func(t *testing.T) {
		_, wt := choreProject(t, []string{"true"}, "internal/foo/a.go")
		t.Setenv(grade.EnvVerdict, "")
		if _, _, err := run(t, "-C", wt, "grade", "verify", "--landing", "00007"); err == nil || !strings.Contains(err.Error(), grade.EnvVerdict) {
			t.Fatalf("err = %v", err)
		}
	})
}
