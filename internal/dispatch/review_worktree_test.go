package dispatch_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// reviewEnv is newEnv with a bare origin and job 00001's branch, one commit ahead of main, pushed
// there. It returns the branch's head.
func reviewEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, e.root, "init", "-q", "--bare", origin)
	testutil.Git(t, e.root, "remote", "add", "origin", origin)
	testutil.Git(t, e.root, "push", "-q", "origin", "main")
	e.d.Config.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	e.d.Git = gitx.Git{}
	branch := dispatch.JobPlanFor(e.d.Config, e.job(t)).Branch
	testutil.Git(t, e.root, "branch", branch)
	testutil.Git(t, e.root, "checkout", "-q", branch)
	testutil.WriteFile(t, e.root, "x.go", "package x\n")
	testutil.Git(t, e.root, "add", "x.go")
	testutil.Git(t, e.root, "commit", "-q", "-m", "feat: x\n\nRotor-Ticket: 00001/02")
	sha := testutil.Git(t, e.root, "rev-parse", "HEAD")
	testutil.Git(t, e.root, "push", "-q", "origin", branch)
	testutil.Git(t, e.root, "checkout", "-q", "main")
	return e, sha
}

func listed(t *testing.T, e *env) []string {
	t.Helper()
	paths, err := gitx.Git{}.Worktrees(t.Context(), e.root)
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// A reviewer's worktree is checked out detached at the commit under review, with setup run in it
// with the hook environment; removing it runs teardown first.
func TestReviewWorktree(t *testing.T) {
	e, sha := reviewEnv(t)
	out := t.TempDir()
	e.d.Config.Setup = []string{`env | grep ^ROTOR_ | sort > "` + out + `/setup.env"; git rev-parse HEAD > "` + out + `/head"`}
	e.d.Config.Teardown = []string{`test -e "$ROTOR_WORKTREE/x.go" && touch "` + out + `/torn"`}
	f := e.job(t)

	path := dispatch.ReviewWorktree(e.d.Config, 1, "security")
	if want := filepath.Join(e.d.Config.WorktreeDir(), "proj-00001-review-security"); path != want {
		t.Fatalf("path = %s, want %s", path, want)
	}
	if err := e.d.AddReviewWorktree(t.Context(), f, path, sha); err != nil {
		t.Fatal(err)
	}
	if head := testutil.Git(t, path, "rev-parse", "HEAD"); head != sha {
		t.Errorf("HEAD = %s, want %s", head, sha)
	}
	if b := testutil.Git(t, path, "branch", "--show-current"); b != "" {
		t.Errorf("on branch %q, want detached", b)
	}
	env, err := os.ReadFile(filepath.Join(out, "setup.env"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ROTOR_BRANCH=rotor/00001-rotor", "ROTOR_JOB=00001", "ROTOR_ROOT=" + e.root, "ROTOR_WORKTREE=" + path,
	} {
		if !strings.Contains(string(env), want+"\n") {
			t.Errorf("setup env lacks %s:\n%s", want, env)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(out, "head")); strings.TrimSpace(string(b)) != sha {
		t.Errorf("setup ran at %q, want %s", b, sha)
	}
	if got := dispatch.ReviewWorktrees(e.d.Config, 1, listed(t, e)); !slices.Equal(got, []string{path}) {
		t.Errorf("ReviewWorktrees = %q, want %q", got, path)
	}
	if got := dispatch.ReviewWorktrees(e.d.Config, 2, listed(t, e)); len(got) != 0 {
		t.Errorf("job 00002's review worktrees = %q", got)
	}

	// Adding it again at the same commit keeps it: setup doesn't run twice.
	if err := os.Remove(filepath.Join(out, "head")); err != nil {
		t.Fatal(err)
	}
	if err := e.d.AddReviewWorktree(t.Context(), f, path, sha); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "head")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("setup ran again on a worktree already at %s", sha)
	}

	note, err := e.d.RemoveReviewWorktree(t.Context(), f, path)
	if err != nil || note != "" {
		t.Fatalf("remove = %q, %v", note, err)
	}
	if _, err := os.Stat(filepath.Join(out, "torn")); err != nil {
		t.Errorf("teardown didn't run in the worktree: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree still there: %v", err)
	}
	if got := dispatch.ReviewWorktrees(e.d.Config, 1, listed(t, e)); len(got) != 0 {
		t.Errorf("git still lists %q", got)
	}
	// Removing what is gone is not an error.
	if _, err := e.d.RemoveReviewWorktree(t.Context(), f, path); err != nil {
		t.Errorf("second remove: %v", err)
	}
}

// A review worktree claims a slot its setup sees; removal frees it after teardown; a failed setup
// frees it too; with none free, nothing is made.
func TestReviewWorktreeSlot(t *testing.T) {
	e, sha := reviewEnv(t)
	data := e.d.Config.Data
	out := t.TempDir()
	e.d.Config.Slots = config.Slots{Min: 3, Max: 3}
	e.d.Config.Setup = []string{`echo "$ROTOR_SLOT" > "` + out + `/setup"`}
	e.d.Config.Teardown = []string{`test -e "` + slot.Path(data, 3) + `" && echo "$ROTOR_SLOT" > "` + out + `/torn"`}
	f := e.job(t)
	path := dispatch.ReviewWorktree(e.d.Config, 1, "tests")
	if err := e.d.AddReviewWorktree(t.Context(), f, path, sha); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "setup")); string(b) != "3\n" {
		t.Errorf("setup saw ROTOR_SLOT %q, want 3", b)
	}
	if recs := slotRecords(t, data); len(recs) != 1 || recs[0].Worktree != path || recs[0].Job != "00001" {
		t.Errorf("records = %+v", recs)
	}
	if env := dispatch.SlotEnv(nil, data, path); env[dispatch.EnvSlot] != "3" {
		t.Errorf("SlotEnv = %v", env)
	}

	// Another review worktree finds none free: it fails with ErrNone and makes nothing.
	other := dispatch.ReviewWorktree(e.d.Config, 1, "design")
	if err := e.d.AddReviewWorktree(t.Context(), f, other, sha); !errors.Is(err, slot.ErrNone) {
		t.Errorf("second add = %v, want ErrNone", err)
	}
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree made without a slot (%v)", err)
	}

	if _, err := e.d.RemoveReviewWorktree(t.Context(), f, path); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "torn")); string(b) != "3\n" {
		t.Errorf("teardown saw %q, want slot 3 still claimed", b)
	}
	if recs := slotRecords(t, data); len(recs) != 0 {
		t.Errorf("records after removal = %+v", recs)
	}

	e.d.Config.Setup = []string{"false"}
	if err := e.d.AddReviewWorktree(t.Context(), f, path, sha); err == nil {
		t.Fatal("add with failing setup succeeded")
	}
	if recs := slotRecords(t, data); len(recs) != 0 {
		t.Errorf("records after failed setup = %+v", recs)
	}

	// A worktree git can't add frees its slot too.
	e.d.Config.Setup = nil
	if err := e.d.AddReviewWorktree(t.Context(), f, path, strings.Repeat("0", 40)); err == nil {
		t.Fatal("add at a missing commit succeeded")
	}
	if recs := slotRecords(t, data); len(recs) != 0 {
		t.Errorf("records after a failed add = %+v", recs)
	}
}

// A failing setup removes the new worktree (teardown first) and reports the failure; a failing
// teardown never keeps one.
func TestReviewWorktreeFailures(t *testing.T) {
	e, sha := reviewEnv(t)
	out := t.TempDir()
	e.d.Config.Setup = []string{"echo broken >&2; false"}
	e.d.Config.Teardown = []string{`touch "` + out + `/torn"; false`}
	f := e.job(t)
	path := dispatch.ReviewWorktree(e.d.Config, 1, "tests")
	err := e.d.AddReviewWorktree(t.Context(), f, path, sha)
	if err == nil || !strings.Contains(err.Error(), "false") {
		t.Fatalf("add with failing setup = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree left after failed setup: %v", err)
	}
	if got := dispatch.ReviewWorktrees(e.d.Config, 1, listed(t, e)); len(got) != 0 {
		t.Errorf("git still lists %q", got)
	}
	if _, err := os.Stat(filepath.Join(out, "torn")); err != nil {
		t.Errorf("teardown didn't run before removal: %v", err)
	}

	e.d.Config.Setup = nil
	if err := e.d.AddReviewWorktree(t.Context(), f, path, sha); err != nil {
		t.Fatal(err)
	}
	note, err := e.d.RemoveReviewWorktree(t.Context(), f, path)
	if err != nil || !strings.HasPrefix(note, "teardown failed: ") {
		t.Fatalf("remove = %q, %v; want a teardown note", note, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed teardown kept the worktree: %v", err)
	}
}

// With isolate off, every reviewer and the judge share one review worktree.
func TestReviewWorktreeShared(t *testing.T) {
	e, sha := reviewEnv(t)
	e.d.Config.Review.Isolate = false
	shared := filepath.Join(e.d.Config.WorktreeDir(), "proj-00001-review")
	for _, name := range []string{"correctness", "security", "judge"} {
		if got := dispatch.ReviewWorktree(e.d.Config, 1, name); got != shared {
			t.Errorf("%s reviews in %s, want %s", name, got, shared)
		}
		if err := e.d.AddReviewWorktree(t.Context(), e.job(t), shared, sha); err != nil {
			t.Fatal(err)
		}
	}
	if got := dispatch.ReviewWorktrees(e.d.Config, 1, listed(t, e)); !slices.Equal(got, []string{shared}) {
		t.Errorf("ReviewWorktrees = %q", got)
	}
}

// A worktree root behind a symlink (macOS's /tmp) still finds a leftover review worktree, which
// reap removes with the job's own.
func TestReapReviewWorktreeSymlinkedRoot(t *testing.T) {
	e, sha := reviewEnv(t)
	link := filepath.Join(t.TempDir(), "wt")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	e.d.Config.WorktreeRoot = link
	res := reapable(t, e)
	f := e.job(t)
	path := dispatch.ReviewWorktree(e.d.Config, 1, "design")
	if err := e.d.AddReviewWorktree(t.Context(), f, path, sha); err != nil {
		t.Fatal(err)
	}
	if got := dispatch.ReviewWorktrees(e.d.Config, 1, listed(t, e)); !slices.Equal(got, []string{path}) {
		t.Fatalf("ReviewWorktrees = %q, want %s (git lists %q)", got, path, listed(t, e))
	}
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Reviews, []string{path}) || got.Worktree != res.Worktree {
		t.Errorf("reap = %+v, want review worktree %s removed", got, path)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("review worktree left: %v", err)
	}
	if f, _ := job.Find(e.root, 1); f.Status != ticket.Failed {
		t.Errorf("status = %s", f.Status)
	}
}

// The landing worktree is named as a review worktree, isolated or not, so ReviewWorktrees lists it
// and reap removes it with the rest.
func TestLandingWorktree(t *testing.T) {
	e, sha := reviewEnv(t)
	f := e.job(t)
	for _, isolate := range []bool{true, false} {
		e.d.Config.Review.Isolate = isolate
		path := dispatch.LandingWorktree(e.d.Config, 1)
		if want := filepath.Join(e.d.Config.WorktreeDir(), "proj-00001-review-landing"); path != want {
			t.Fatalf("isolate %v: path = %s, want %s", isolate, path, want)
		}
	}
	path := dispatch.LandingWorktree(e.d.Config, 1)
	if err := e.d.AddReviewWorktree(t.Context(), f, path, sha); err != nil {
		t.Fatal(err)
	}
	paths, err := e.d.Git.Worktrees(t.Context(), e.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := dispatch.ReviewWorktrees(e.d.Config, 1, paths); len(got) != 1 || got[0] != path {
		t.Fatalf("ReviewWorktrees = %q, want %s", got, path)
	}
	if _, err := e.d.RemoveReviewWorktree(t.Context(), f, path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("landing worktree left: %v", err)
	}
}
