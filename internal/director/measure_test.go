package director_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
)

func TestParseMeasure(t *testing.T) {
	for _, tc := range []struct {
		out            string
		passing, total float64
		bad            bool
	}{
		{"ok 12 tests\n{\"passing\":40,\"total\":50}\n", 40, 50, false},
		{"73.5\n", 73.5, 0, false},
		{"", 0, 0, true},
		{"{\"passing\":60,\"total\":50}", 0, 0, true},
		{"{\"passing\":1}", 0, 0, true},
		{"FAIL\n", 0, 0, true},
		{"NaN\n", 0, 0, true},
		{"-Inf\n", 0, 0, true},
		{"{\"passing\":1,\"total\":1e400}", 0, 0, true},
	} {
		p, tot, err := director.ParseMeasure([]byte(tc.out))
		if (err != nil) != tc.bad || p != tc.passing || tot != tc.total {
			t.Errorf("ParseMeasure(%q) = %v, %v, %v", tc.out, p, tot, err)
		}
	}
}

// measureEnv is a project with a bare origin and goal port whose measure is command, the
// measurer over a fake core and no app (headless).
func measureEnv(t *testing.T, command string, extra ...string) (director.Measurer, *hctest.Fake, string) {
	t.Helper()
	root := testutil.GitRepo(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, root, "init", "-q", "--bare", origin)
	testutil.Git(t, root, "remote", "add", "origin", origin)
	testutil.WriteFile(t, root, "score.txt", "7\n")
	testutil.Git(t, root, "add", "score.txt")
	testutil.Git(t, root, "commit", "-q", "-m", "score")
	testutil.Git(t, root, "push", "-q", "origin", "main")
	cfg := config.Default(root)
	cfg.Data = t.TempDir()
	cfg.Project = "proj"
	cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	fm := "status: active\ndone_when: \"passing == total\"\nbudget:\n  total: 10\nmeasure:\n  command: |-\n    " + command + "\n"
	for _, e := range extra {
		fm += e + "\n"
	}
	testutil.WriteFile(t, cfg.Data, "goals/port/goal.md", "---\n"+fm+"---\n# port - Port\n")
	core := hctest.New()
	return director.Measurer{D: &dispatch.Dispatcher{Config: cfg, Core: core, Git: gitx.Git{}}, Rotor: "/bin/rotor"}, core, root
}

func points(t *testing.T, data string) []goal.Point {
	t.Helper()
	pts, err := goal.Measures(data, "port")
	if err != nil {
		t.Fatal(err)
	}
	return pts
}

// A good run measures the default branch's head in the measure worktree, with setup and teardown
// around it, appends the point and removes the worktree.
func TestRunAppendsPoint(t *testing.T) {
	m, _, root := measureEnv(t, `echo running; printf '{"passing":%s,"total":10}\n' "$(cat score.txt)"`)
	out := t.TempDir()
	m.D.Config.Setup = []string{"touch " + out + "/setup"}
	m.D.Config.Teardown = []string{"touch " + out + "/torn"}
	head := testutil.Git(t, root, "rev-parse", "origin/main")
	var w strings.Builder
	p, err := m.Run(t.Context(), "port", &w)
	if err != nil {
		t.Fatal(err)
	}
	if p.Err != "" || p.Passing != 7 || p.Total != 10 || p.Head != head || p.TS.IsZero() {
		t.Fatalf("point = %s (err %q, head %s), want 7/10 at %s", p, p.Err, p.Head, head)
	}
	if pts := points(t, m.D.Config.Data); len(pts) != 1 || pts[0] != p {
		t.Errorf("measure.jsonl = %+v, want [%+v]", pts, p)
	}
	for _, f := range []string{"setup", "torn"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Errorf("%s didn't run: %v", f, err)
		}
	}
	if _, err := os.Stat(dispatch.MeasureWorktree(m.D.Config, "port")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("measure worktree left: %v", err)
	}
	if !strings.Contains(w.String(), "running") || !strings.Contains(w.String(), "measure: 7/10") {
		t.Errorf("terminal output:\n%s", w.String())
	}
	rec, ok, err := director.ReadRecord(m.D.Config.Data, "port")
	if err != nil || !ok || rec.Finished == nil || rec.Point == nil || *rec.Point != p || rec.Head != head {
		t.Errorf("record = %+v, %v, %v", rec, ok, err)
	}
}

// A crash, a timeout, unparseable output and a failed setup each append an err point.
func TestRunErrPoints(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		extra         []string
		setup         string
		want          string
	}{
		{"crash", "echo 3; exit 2", nil, "", "exit status 2"},
		{"timeout", "sleep 5", []string{"  timeout: 100ms"}, "", "timed out after 100ms"},
		{"unparseable", "echo all good", nil, "", "neither JSON nor a finite number"},
		{"setup", "echo 3", nil, "false", "worktree: "},
		{"nan", "echo NaN", nil, "", "finite number"},
		{"inf", "echo +Inf", nil, "", "finite number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _ := measureEnv(t, tc.command, tc.extra...)
			if tc.setup != "" {
				m.D.Config.Setup = []string{tc.setup}
			}
			p, err := m.Run(t.Context(), "port", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(p.Err, tc.want) || p.Passing != 0 {
				t.Errorf("point = %s, err %q; want err %q", p, p.Err, tc.want)
			}
			if pts := points(t, m.D.Config.Data); len(pts) != 1 || pts[0].Err == "" {
				t.Errorf("measure.jsonl = %+v", pts)
			}
			if _, ok, _ := goal.LastMeasure(m.D.Config.Data, "port"); ok {
				t.Error("an err point counts as a usable measure")
			}
			if _, err := os.Stat(dispatch.MeasureWorktree(m.D.Config, "port")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("measure worktree left: %v", err)
			}
		})
	}
}

// measure.hooks false skips the repo's setup and teardown.
func TestRunWithoutHooks(t *testing.T) {
	m, _, _ := measureEnv(t, "echo 5", "  hooks: false")
	m.D.Config.Setup = []string{"false"}
	p, err := m.Run(t.Context(), "port", nil)
	if err != nil || p.Err != "" || p.Passing != 5 {
		t.Fatalf("point = %s (err %q), %v", p, p.Err, err)
	}
}

// Start records the head and runs --run in a measurer terminal labelled with the goal; a second
// start is refused while it is live, and allowed once it finished.
func TestStart(t *testing.T) {
	m, core, root := measureEnv(t, "echo 1")
	m.D.Config.Slots = config.Slots{} // none
	rec, err := m.Start(t.Context(), "port")
	if err != nil {
		t.Fatal(err)
	}
	if want := testutil.Git(t, root, "rev-parse", "origin/main"); rec.Head != want || rec.Terminal == "" || rec.Finished != nil {
		t.Errorf("record = %+v, want head %s and a terminal", rec, want)
	}
	if got, ok, _ := director.ReadRecord(m.D.Config.Data, "port"); !ok || got.Terminal != rec.Terminal || got.Head != rec.Head {
		t.Errorf("stored record = %+v", got)
	}
	term, err := core.Get(t.Context(), rec.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if term.Label(hc.LabelRole) != hc.RoleMeasurer || term.Label(hc.LabelGoal) != "port" || term.Job() != "" || !term.Judges() {
		t.Errorf("labels = %v", term.Labels)
	}
	if got := strings.Join(term.Argv, " "); got != "/bin/rotor goal measure --run port" || term.Cwd != root {
		t.Errorf("runs %q in %s", got, term.Cwd)
	}
	if _, err := m.Start(t.Context(), "port"); !errors.Is(err, director.ErrMeasuring) {
		t.Errorf("second start = %v, want ErrMeasuring", err)
	}
	if err := core.Finish(rec.Terminal, 0); err != nil {
		t.Fatal(err)
	}
	again, err := m.Start(t.Context(), "port")
	if err != nil {
		t.Fatalf("start after the first finished: %v", err)
	}
	if again.Terminal == rec.Terminal {
		t.Error("the finished terminal was reused")
	}
	if _, err := core.Get(t.Context(), rec.Terminal); err == nil {
		t.Error("the finished measurer wasn't closed")
	}
}

// A record started moments ago without a terminal yet is a start in progress; an old one is not.
func TestStartInProgress(t *testing.T) {
	m, _, _ := measureEnv(t, "echo 1")
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	testutil.WriteFile(t, m.D.Config.Data, "state/director/port/measure.json",
		`{"head":"abc","started":"2026-12-01T09:59:30Z"}`)
	if _, err := m.Start(t.Context(), "port"); !errors.Is(err, director.ErrMeasuring) {
		t.Errorf("start beside a start in progress = %v, want ErrMeasuring", err)
	}
	now = now.Add(director.StartingFor)
	if _, err := m.Start(t.Context(), "port"); err != nil {
		t.Errorf("start past a dead start: %v", err)
	}
}

// A goal without a measure has nothing to run.
func TestNoMeasure(t *testing.T) {
	m, _, _ := measureEnv(t, "echo 1")
	testutil.WriteFile(t, m.D.Config.Data, "goals/plain/goal.md", "---\nstatus: active\ndone_when: x\n---\n# plain\n")
	if _, err := m.Start(t.Context(), "plain"); !errors.Is(err, director.ErrNoMeasure) {
		t.Errorf("Start = %v, want ErrNoMeasure", err)
	}
	if _, err := m.Run(t.Context(), "plain", nil); !errors.Is(err, director.ErrNoMeasure) {
		t.Errorf("Run = %v, want ErrNoMeasure", err)
	}
}

// A huge last line is clipped in Err, and the history stays readable.
func TestRunLongOutput(t *testing.T) {
	m, _, _ := measureEnv(t, "head -c 70000 /dev/zero | tr '\\0' x; echo")
	p, err := m.Run(t.Context(), "port", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Err == "" || len([]rune(p.Err)) > 2*director.MaxErr {
		t.Errorf("err is %d characters, want an err of at most about %d", len(p.Err), director.MaxErr)
	}
	if pts := points(t, m.D.Config.Data); len(pts) != 1 || pts[0].Err != p.Err {
		t.Errorf("measure.jsonl = %d points", len(pts))
	}
}

// Run measures the head Start recorded, even after the default branch moved on; once that record
// finished, a later run measures the default branch's new head.
func TestRunAtRecordedHead(t *testing.T) {
	m, _, root := measureEnv(t, "cat score.txt")
	rec, err := m.Start(t.Context(), "port")
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, "score.txt", "9\n")
	testutil.Git(t, root, "commit", "-q", "-am", "better")
	testutil.Git(t, root, "push", "-q", "origin", "main")
	newHead := testutil.Git(t, root, "rev-parse", "origin/main")
	p, err := m.Run(t.Context(), "port", nil)
	if err != nil || p.Head != rec.Head || p.Passing != 7 {
		t.Fatalf("first run = %s at %s (%q), %v; want 7 at %s", p, p.Head, p.Err, err, rec.Head)
	}
	p, err = m.Run(t.Context(), "port", nil)
	if err != nil || p.Head != newHead || p.Passing != 9 {
		t.Fatalf("second run = %s at %s (%q), %v; want 9 at %s", p, p.Head, p.Err, err, newHead)
	}
}

// A start whose terminal fails leaves no record, so the next start isn't refused.
func TestStartFailureRemovesRecord(t *testing.T) {
	m, core, _ := measureEnv(t, "echo 1")
	core.Fail("terminal.run", errors.New("boom"))
	if _, err := m.Start(t.Context(), "port"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("start = %v, want boom", err)
	}
	if _, ok, err := director.ReadRecord(m.D.Config.Data, "port"); ok || err != nil {
		t.Errorf("record left after a failed start: %v, %v", ok, err)
	}
	core.Fail("terminal.run", nil)
	if _, err := m.Start(t.Context(), "port"); err != nil {
		t.Errorf("start after a failed one: %v", err)
	}
}

// A run killed before its cleanup leaves its worktree, dirty, at the head the next run measures:
// that run starts from a clean worktree, with setup.
func TestRunReplacesLeftoverWorktree(t *testing.T) {
	m, _, root := measureEnv(t, "cat score.txt")
	marker := filepath.Join(t.TempDir(), "setup")
	m.D.Config.Setup = []string{"touch " + marker}
	path := dispatch.MeasureWorktree(m.D.Config, "port")
	head := testutil.Git(t, root, "rev-parse", "origin/main")
	testutil.Git(t, root, "worktree", "add", "-q", "--detach", path, head)
	testutil.WriteFile(t, path, "score.txt", "99\n")
	p, err := m.Run(t.Context(), "port", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Err != "" || p.Passing != 7 || p.Head != head {
		t.Errorf("point = %s (err %q) at %s, want 7 at %s", p, p.Err, p.Head, head)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("setup didn't run: %v", err)
	}
}
