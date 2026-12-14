package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/testutil"
)

// legacyProject is a repository laid out as before the data directory: job 00001 (status) and
// its ticket in .scratch/, an event log in .rotor/.
func legacyProject(t *testing.T, status string) string {
	t.Helper()
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, repo, filepath.Join(home.LegacyJobs, "one-00001", "spec.md"), "---\nstatus: "+status+"\n---\n# One\n")
	testutil.WriteFile(t, repo, filepath.Join(home.LegacyJobs, "one-00001", "issues", "01-a.md"), "---\ntitle: A\nstatus: done\n---\n")
	testutil.WriteFile(t, repo, filepath.Join(home.LegacyState, "events.jsonl"), "")
	testutil.WriteFile(t, repo, filepath.Join(home.LegacyState, "results", "00001.md"), "result\n")
	return repo
}

// tree lists the files under dir, relative, with their content.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		data, _ := os.ReadFile(path)
		b.WriteString(rel + ": " + string(data) + "\n")
		return nil
	})
	return b.String()
}

func TestMigrateCmd(t *testing.T) {
	noCore(t)
	repo := legacyProject(t, "done")
	data := dataDir(t, repo)

	// Before: commands refuse, naming rotor migrate; doctor runs.
	for _, args := range [][]string{{"ticket", "ls"}, {"job", "show", "1"}, {"stats"}} {
		if _, _, err := run(t, append([]string{"-C", repo}, args...)...); err == nil || !strings.Contains(err.Error(), "rotor migrate") {
			t.Errorf("%v: err = %v, want it to name rotor migrate", args, err)
		}
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("a refused command made the data directory: %v", err)
	}

	out, _, err := run(t, "-C", repo, "migrate")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"moved " + filepath.Join(repo, home.LegacyJobs, "one-00001") + " to " + filepath.Join(data, home.Jobs, "one-00001"),
		"moved " + filepath.Join(repo, home.LegacyState) + " to " + filepath.Join(data, home.State),
	} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	if got := tree(t, data); got != "checkout: "+repo+"\n\n"+
		"jobs/one-00001/issues/01-a.md: ---\ntitle: A\nstatus: done\n---\n\n"+
		"jobs/one-00001/spec.md: ---\nstatus: done\n---\n# One\n\n"+
		"state/events.jsonl: \n"+
		"state/results/00001.md: result\n\n" {
		t.Errorf("data directory:\n%s", got)
	}
	for _, d := range []string{home.LegacyJobs, home.LegacyState} {
		if _, err := os.Stat(filepath.Join(repo, d)); !os.IsNotExist(err) {
			t.Errorf("%s still in the checkout: %v", d, err)
		}
	}
	// After: commands read the moved job.
	if out, _, err := run(t, "-C", repo, "job", "show", "1"); err != nil || !strings.Contains(out, "One") {
		t.Errorf("job show after migrate = %q, %v", out, err)
	}
	// A note an agent leaves in .scratch/ afterwards isn't a job: commands still run, and migrate
	// leaves it where it is.
	testutil.WriteFile(t, repo, filepath.Join(home.LegacyJobs, "plan.md"), "a plan\n")
	if _, _, err := run(t, "-C", repo, "ticket", "ls"); err != nil {
		t.Errorf("ticket ls with a note in %s: %v", home.LegacyJobs, err)
	}
	out, _, err = run(t, "-C", repo, "migrate")
	if err != nil || !strings.Contains(out, "nothing to move") || !strings.Contains(out, "left "+filepath.Join(repo, home.LegacyJobs)+" in place") {
		t.Errorf("migrate with a note = %q, %v", out, err)
	}
}

func TestMigrateRefuses(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  string
		prepare func(t *testing.T, repo, data string)
		want    string
	}{
		{"active job", "grading", nil, "00001 (grading)"},
		{"board running", "done", func(t *testing.T, repo, _ string) {
			f, err := os.OpenFile(filepath.Join(repo, home.LegacyState, "lock"), os.O_RDWR|os.O_CREATE, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal(err)
			}
		}, "a rotor board is running"},
		{"target holds files", "done", func(t *testing.T, _, data string) {
			testutil.WriteFile(t, data, filepath.Join(home.Jobs, "other-00009", "spec.md"), "other")
		}, "already holds files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := legacyProject(t, tc.status)
			data := dataDir(t, repo)
			if tc.prepare != nil {
				tc.prepare(t, repo, data)
			}
			before, beforeData := tree(t, repo), tree(t, data)
			_, _, err := run(t, "-C", repo, "migrate")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if got := tree(t, repo); got != before {
				t.Errorf("checkout changed:\n%s\nwant\n%s", got, before)
			}
			if got := tree(t, data); got != beforeData {
				t.Errorf("data directory changed:\n%s\nwant\n%s", got, beforeData)
			}
		})
	}
}

// A second clone of a project, with the same project name, is refused naming both checkouts and
// ROTOR_PROJECT; with its own ROTOR_PROJECT it works.
func TestSecondCloneRefused(t *testing.T) {
	first := testutil.GitRepo(t)
	testutil.WriteFile(t, first, "rotor.toml", "project = \"shared\"\n")
	second := testutil.GitRepo(t)
	testutil.WriteFile(t, second, "rotor.toml", "project = \"shared\"\n")
	if _, _, err := run(t, "-C", first, "ticket", "ls"); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(t, "-C", second, "ticket", "ls")
	if err == nil || !strings.Contains(err.Error(), first) || !strings.Contains(err.Error(), second) ||
		!strings.Contains(err.Error(), "ROTOR_PROJECT") {
		t.Fatalf("err = %v, want both checkouts and ROTOR_PROJECT", err)
	}
	t.Setenv(home.ProjectEnv, "shared-2")
	if _, _, err := run(t, "-C", second, "ticket", "ls"); err != nil {
		t.Errorf("with ROTOR_PROJECT: %v", err)
	}
}
