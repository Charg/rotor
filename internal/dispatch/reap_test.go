package dispatch_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// transcript is a one-request Opus transcript with in input and out output tokens.
func transcript(in, out int) string {
	return `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","message":{"id":"m","model":"claude-opus-5-5","usage":{"input_tokens":` +
		strconv.Itoa(in) + `,"output_tokens":` + strconv.Itoa(out) + `}}}` + "\n"
}

func loadDigest(root string) (cost.Digest, error) {
	var d cost.Digest
	data, err := os.ReadFile(cost.DigestPath(root, 1))
	if err == nil {
		err = json.Unmarshal(data, &d)
	}
	return d, err
}

// Reap writes the job's cost digest from the sessions its event log records, before removing
// anything, and rewrites it only when it changed.
func TestReapWritesCostDigest(t *testing.T) {
	e := newEnv(t)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	testutil.WriteFile(t, claude, "projects/-wt-00001/aaaa-1.jsonl", transcript(1_000_000, 0))
	testutil.WriteFile(t, claude, "projects/-wt-00001/bbbb-2.jsonl", transcript(0, 1_000_000))
	testutil.WriteFile(t, claude, "projects/-wt-00001/cccc-3.jsonl", transcript(500_000, 0))
	for _, ev := range []events.Event{
		{Ticket: "00001", From: "ready", To: "in-progress", Actor: "rotor", Detail: "worker t1, session aaaa-1"},
		{Ticket: "00001", From: "in-progress", To: "grading", Actor: "worker"},
		{Ticket: "00001", Actor: "rotor", Detail: "grade: grader t2 for 00001/02, session bbbb-2; grader t3 for 00001/04, session cccc-3"},
		{Ticket: "00001", Actor: "rotor", Detail: "grade: 00001/04: no verdict; retrying with grader t4, session dddd-4"},
	} {
		e.must(events.Append(e.root, ev))
	}
	if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}

	res, err := e.d.Reap(t.Context(), 1, false)
	if err != nil || res.Digest != "" {
		t.Fatalf("reap = %+v, %v", res, err)
	}
	d, err := loadDigest(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if d.Serial != 1 || d.Slug != "rotor" || d.Kind != "feature" || d.Tickets != 3 {
		t.Errorf("digest job = %d %q %q %d", d.Serial, d.Slug, d.Kind, d.Tickets)
	}
	type row struct {
		id, role, subject string
		round             int
		missing           bool
	}
	var got []row
	for _, s := range d.Sessions {
		got = append(got, row{s.ID, s.Role, s.Subject, s.Round, s.Missing})
	}
	want := []row{
		{"aaaa-1", "worker", "", 1, false},
		{"bbbb-2", "grader", "00001/02", 1, false},
		{"cccc-3", "grader", "00001/04", 1, false},
		{"dddd-4", "grader", "00001/04", 1, true},
	}
	if len(got) != len(want) {
		t.Fatalf("sessions = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("session %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// Opus: $4 input, $20 output per Mtok.
	if w := d.Totals.Roles["worker"]; w.Dollars.Total != 4 || w.Tokens.Input != 1_000_000 {
		t.Errorf("worker = %+v", w)
	}
	if g := d.Totals.Roles["grader"]; g.Sessions != 2 || g.Dollars.Total != 22 || g.Tokens.Output != 1_000_000 {
		t.Errorf("grader = %+v", g)
	}
	if a := d.Totals.All; a.Dollars.Total != 26 || a.Dollars.Input != 6 || a.Dollars.Output != 20 || d.Missing != 1 {
		t.Errorf("all = %+v, missing %d", a, d.Missing)
	}

	path := cost.DigestPath(e.root, 1)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	e.must(os.Chtimes(path, old, old))
	if _, err := e.d.Reap(t.Context(), 1, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("second reap rewrote an unchanged digest (%v)", err)
	}
}

// A digest that can't be written doesn't stop the reap: it is noted in the result.
func TestReapDigestFailureDoesNotStopReap(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	e.must(events.Append(e.root, events.Event{Ticket: "00001", Detail: "worker t1, session aaaa-1"}))
	testutil.WriteFile(t, e.root, cost.Dir, "not a directory")

	got, err := e.d.Reap(t.Context(), 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Digest, "cost digest failed: ") || got.Worktree != res.Worktree {
		t.Errorf("reap = %+v", got)
	}
	e.assertClean(t)
}

// No session in the log, no digest.
func TestReapWithoutSessionsWritesNoDigest(t *testing.T) {
	e := newEnv(t)
	if _, err := e.d.Reap(t.Context(), 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.root, cost.Dir)); !os.IsNotExist(err) {
		t.Errorf("costs dir: %v", err)
	}
}

// commitOn commits file on the branch checked out in worktree and returns the new head.
func commitOn(t *testing.T, worktree, file string) string {
	t.Helper()
	testutil.WriteFile(t, worktree, file, file+"\n")
	testutil.Git(t, worktree, "add", file)
	testutil.Git(t, worktree, "commit", "-q", "-m", file)
	return testutil.Git(t, worktree, "rev-parse", "HEAD")
}

// A reap backs a failed job's branch with commits up to rotor/backup/<NNNNN> at the same commit;
// a second backup of the job gets the -<sha7> suffix. With DropBranch it is deleted, and a branch
// with no commits of its own is deleted without it.
func TestReapBacksUpBranch(t *testing.T) {
	e := newEnv(t)
	first := reapable(t, e)
	head := commitOn(t, first.Worktree, "a.txt")
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != first.Branch || got.Backup != "rotor/backup/00001" {
		t.Fatalf("reap = %+v", got)
	}
	if sha := testutil.Git(t, e.root, "rev-parse", "refs/heads/rotor/backup/00001"); sha != head {
		t.Errorf("backup at %s, want %s", sha, head)
	}
	if ok, _ := (gitx.Git{}).BranchExists(t.Context(), e.root, first.Branch); ok {
		t.Errorf("branch %s kept under its own name", first.Branch)
	}

	// The job is dispatched again on its recorded branch, fails again and is reaped again.
	_, _, err = job.Transition(e.root, job.Request{Serial: 1, From: ticket.Failed, To: ticket.Ready, Actor: ticket.Human})
	e.must(err)
	second, err := e.d.DispatchJob(t.Context(), 1)
	e.must(err)
	head2 := commitOn(t, second.Worktree, "b.txt")
	_, _, err = job.Transition(e.root, job.Request{Serial: 1, From: ticket.InProgress, To: ticket.Failed, Actor: ticket.Rotor})
	e.must(err)
	e.must(e.core.Finish(second.Terminal, 1))
	got, err = e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "rotor/backup/00001-" + head2[:7]; got.Backup != want {
		t.Errorf("second backup = %q, want %q", got.Backup, want)
	}
	if sha := testutil.Git(t, e.root, "rev-parse", "refs/heads/rotor/backup/00001"); sha != head {
		t.Errorf("first backup moved to %s", sha)
	}
}

func TestReapDropBranch(t *testing.T) {
	t.Run("DropBranch deletes a branch with commits", func(t *testing.T) {
		e := newEnv(t)
		first := reapable(t, e)
		commitOn(t, first.Worktree, "a.txt")
		got, err := e.d.ReapWith(t.Context(), 1, dispatch.ReapOptions{DropBranch: true})
		if err != nil {
			t.Fatal(err)
		}
		if got.Backup != "" || got.Branch != first.Branch {
			t.Errorf("reap = %+v", got)
		}
		if out := testutil.Git(t, e.root, "branch", "--list", "rotor/*"); out != "" {
			t.Errorf("branches left: %q", out)
		}
	})
	t.Run("a branch with no commits of its own is deleted", func(t *testing.T) {
		e := newEnv(t)
		first := reapable(t, e)
		got, err := e.d.Reap(t.Context(), 1, false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Backup != "" || got.Branch != first.Branch {
			t.Errorf("reap = %+v", got)
		}
		if out := testutil.Git(t, e.root, "branch", "--list", "rotor/*"); out != "" {
			t.Errorf("branches left: %q", out)
		}
	})
	t.Run("an active job reaped without DropBranch is backed up", func(t *testing.T) {
		e := newEnv(t)
		first, err := e.d.DispatchJob(t.Context(), 1)
		e.must(err)
		commitOn(t, first.Worktree, "a.txt")
		got, err := e.d.ReapWith(t.Context(), 1, dispatch.ReapOptions{Active: true})
		if err != nil {
			t.Fatal(err)
		}
		if got.Backup != "rotor/backup/00001" {
			t.Errorf("reap = %+v", got)
		}
	})
	t.Run("force alone backs up", func(t *testing.T) {
		e := newEnv(t)
		first, err := e.d.DispatchJob(t.Context(), 1)
		e.must(err)
		commitOn(t, first.Worktree, "a.txt")
		got, err := e.d.Reap(t.Context(), 1, true)
		if err != nil {
			t.Fatal(err)
		}
		if got.Backup != "rotor/backup/00001" {
			t.Errorf("reap = %+v", got)
		}
	})
}

// reapable dispatches job 00001 and fails it, so it can be reaped without force.
func reapable(t *testing.T, e *env) dispatch.Result {
	t.Helper()
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	return res
}

// Reap runs teardown in the worktree, while it still exists, then removes the worktree and branch.
func TestReapRunsTeardown(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Teardown = []string{`test -e "$ROTOR_WORKTREE/.git" && test "$ROTOR_BRANCH" = "$(git branch --show-current)" && touch "$ROTOR_ROOT/torn-$ROTOR_JOB"`}
	res := reapable(t, e)
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil || got.Teardown != "" {
		t.Fatalf("reap = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "torn-00001")); err != nil {
		t.Errorf("teardown didn't run in the worktree: %v", err)
	}
	if got.Worktree != res.Worktree || got.Branch != res.Branch {
		t.Errorf("reap = %+v, want worktree and branch removed", got)
	}
	e.assertClean(t)
}

// A failing teardown is noted and doesn't stop the reap.
func TestReapTeardownFails(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Teardown = []string{"echo stuck >&2; false"}
	reapable(t, e)
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := `teardown failed: "echo stuck >&2; false": exit status 1`; got.Teardown != want {
		t.Errorf("Teardown = %q, want %q", got.Teardown, want)
	}
	if got.Worktree == "" || got.Branch == "" {
		t.Errorf("reap = %+v, want worktree and branch removed", got)
	}
	e.assertClean(t)
}

// Reap runs no teardown when there is no worktree to tear down, or when it removes nothing.
func TestReapSkipsTeardown(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, *env, dispatch.Result)
		force   bool
		wantErr bool
	}{
		{"worktree already gone", func(t *testing.T, e *env, res dispatch.Result) {
			testutil.Git(t, e.root, "worktree", "remove", "--force", res.Worktree)
		}, false, false},
		{"active job refused", func(t *testing.T, e *env, _ dispatch.Result) {
			if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.Ready, Actor: ticket.Human}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.InProgress, Actor: ticket.Rotor}); err != nil {
				t.Fatal(err)
			}
		}, false, true},
		{"closing a terminal fails", func(_ *testing.T, e *env, _ dispatch.Result) {
			e.core.Fail("terminal.kill", errors.New("boom"))
		}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			marker := filepath.Join(t.TempDir(), "torn")
			e.d.Config.Teardown = []string{"touch " + marker}
			res := reapable(t, e)
			tc.prepare(t, e, res)
			_, err := e.d.Reap(t.Context(), 1, tc.force)
			if (err != nil) != tc.wantErr {
				t.Fatalf("reap err = %v, want error %v", err, tc.wantErr)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("teardown ran (%v)", err)
			}
		})
	}
}

// previewed gives job 00001 a preview built at sha, with its artifacts, and a live previewer.
func previewed(t *testing.T, e *env, teardown string) (artifacts, previewer string) {
	t.Helper()
	e.d.Config.Preview = config.Preview{Build: []string{"true"}, Teardown: []string{teardown}, Timeout: time.Minute}
	id := ticket.JobID(1)
	if _, err := preview.Update(e.root, id, func(r *preview.Record) error {
		r.Attempt = &preview.Attempt{SHA: "abc", Outcome: preview.Built, Ran: true}
		r.Built = "abc"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	artifacts = preview.ArtifactsDir(e.d.Config, id)
	testutil.WriteFile(t, artifacts, "app.apk", "apk")
	term, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RolePreviewer, hc.LabelPreview: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	return artifacts, term.Address
}

// Reaping a done or a failed job closes its previewer, runs [preview] teardown once in its
// worktree with ROTOR_JOB set, then deletes the preview's artifacts and record.
func TestReapFinishesPreview(t *testing.T) {
	for _, status := range []ticket.Status{ticket.Done, ticket.Failed} {
		t.Run(string(status), func(t *testing.T) {
			e := newEnv(t)
			res := reapable(t, e)
			if status == ticket.Done {
				spec := filepath.Join(e.root, "jobs/rotor-00001/spec.md")
				b, err := os.ReadFile(spec)
				e.must(err)
				e.must(os.WriteFile(spec, []byte(strings.Replace(string(b), "status: failed", "status: done", 1)), 0o644))
			}
			log := filepath.Join(t.TempDir(), "torn")
			artifacts, previewer := previewed(t, e, `test -e "$ROTOR_WORKTREE/.git" && test "$ROTOR_PREVIEW_SHA" = abc && echo "$ROTOR_JOB" >> `+log)
			got, err := e.d.Reap(t.Context(), 1, false)
			if err != nil || got.Teardown != "" || got.Worktree != res.Worktree {
				t.Fatalf("reap = %+v, %v", got, err)
			}
			if b, err := os.ReadFile(log); err != nil || string(b) != "00001\n" {
				t.Errorf("teardown log = %q, %v; want it run once with ROTOR_JOB", b, err)
			}
			if _, err := os.Stat(artifacts); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("artifacts left: %v", err)
			}
			if preview.Exists(e.root, ticket.JobID(1)) {
				t.Error("preview record left")
			}
			if !slices.Contains(got.Terminals, previewer) {
				t.Errorf("previewer %s not closed: %+v", previewer, got)
			}
			e.assertClean(t)
		})
	}
}

// A failing preview teardown is noted in the reap's result and still removes everything.
func TestReapPreviewTeardownFails(t *testing.T) {
	e := newEnv(t)
	reapable(t, e)
	artifacts, _ := previewed(t, e, "exit 4")
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := `preview teardown failed: "exit 4": exit status 4`; got.Teardown != want {
		t.Errorf("Teardown = %q, want %q", got.Teardown, want)
	}
	if _, err := os.Stat(artifacts); !errors.Is(err, os.ErrNotExist) || preview.Exists(e.root, ticket.JobID(1)) {
		t.Errorf("artifacts or record left: %v", err)
	}
	e.assertClean(t)
}

// A job's live shaping session is a person's: reap leaves it running.
func TestReapLeavesShaper(t *testing.T) {
	e := newEnv(t)
	shaper, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelJob: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.Terminals, shaper.Address) {
		t.Errorf("reap closed the shaping session: %+v", res)
	}
	if term, err := e.core.Get(t.Context(), shaper.Address); err != nil || !term.Live() {
		t.Errorf("shaping session after reap: %+v, %v", term, err)
	}
}

// An orphan worktree (named for a job that no longer exists) gets teardown with the hook
// environment, its serial and its branch, and is then removed; its branch is kept. A failing
// teardown is a note and never keeps the worktree.
func TestRemoveOrphanWorktree(t *testing.T) {
	for _, fail := range []bool{false, true} {
		e := newEnv(t)
		e.d.Git = gitx.Git{}
		e.d.Config.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
		out := t.TempDir()
		e.d.Config.Teardown = []string{`env | grep ^ROTOR_ | sort > "` + out + `/teardown.env"`}
		if fail {
			e.d.Config.Teardown = []string{"false"}
		}
		path := filepath.Join(e.d.Config.WorktreeDir(), "00009")
		testutil.Git(t, e.root, "worktree", "add", "-q", "-b", "rotor/00009-gone", path)

		note, err := e.d.RemoveOrphanWorktree(t.Context(), "", path, 9)
		if err != nil {
			t.Fatal(err)
		}
		if fail {
			if want := `teardown failed: "false": exit status 1`; note != want {
				t.Errorf("note = %q, want %q", note, want)
			}
		} else {
			if note != "" {
				t.Errorf("note = %q", note)
			}
			env, err := os.ReadFile(filepath.Join(out, "teardown.env"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"ROTOR_BRANCH=rotor/00009-gone", "ROTOR_JOB=00009", "ROTOR_ROOT=" + e.root, "ROTOR_WORKTREE=" + path} {
				if !strings.Contains(string(env), want+"\n") {
					t.Errorf("teardown env lacks %s:\n%s", want, env)
				}
			}
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("orphan worktree kept (%v)", err)
		}
		if slices.ContainsFunc(listed(t, e), func(p string) bool { return filepath.Base(p) == "00009" }) {
			t.Error("git still lists the orphan")
		}
		testutil.Git(t, e.root, "rev-parse", "--verify", "--quiet", "refs/heads/rotor/00009-gone")
		// Again: git no longer lists it, so it is skipped.
		if note, err := e.d.RemoveOrphanWorktree(t.Context(), "", path, 9); note != "" || err != nil {
			t.Errorf("second removal = %q, %v", note, err)
		}
	}
}

// PruneWorktrees clears the entry of a worktree whose directory was deleted by hand.
func TestPruneWorktrees(t *testing.T) {
	e := newEnv(t)
	e.d.Git = gitx.Git{}
	path := filepath.Join(t.TempDir(), "00012")
	testutil.Git(t, e.root, "worktree", "add", "-q", "--detach", path, "HEAD")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := e.d.PruneWorktrees(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if got := listed(t, e); len(got) != 1 {
		t.Errorf("worktrees after prune = %q", got)
	}
}

func TestNamedSerial(t *testing.T) {
	cfg := config.Default("/r")
	cfg.Project = "proj"
	for base, want := range map[string]int{
		"00009": 9, "proj-00010-review": 10, "proj-00010-review-judge": 10, "123456": 123456,
		"0009": 0, "00000": 0, "other-00010-review": 0, "proj-00010": 0, "proj-00010-reviewer": 0, "scratch": 0,
	} {
		got, _, ok := dispatch.NamedSerial(cfg, base)
		if got != want || ok != (want != 0) {
			t.Errorf("NamedSerial(%q) = %d, %v, want %d", base, got, ok, want)
		}
	}
}
