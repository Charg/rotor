package dispatch_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// failAndRetry dispatches job 00001, commits work.txt on its branch, leaves wip.txt uncommitted,
// starts a live grader beside the worker and moves the job through the given statuses (after
// in-progress) to failed with detail, then back to ready as a person's retry, with comments under
// the spec's ## Comments when not "". It returns the first worker and the grader.
func failAndRetry(t *testing.T, e *env, via []ticket.Status, detail, comments string) (dispatch.Result, hc.Terminal) {
	t.Helper()
	first, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, first.Worktree, "work.txt", "x\n")
	testutil.Git(t, first.Worktree, "add", "work.txt")
	testutil.Git(t, first.Worktree, "commit", "-q", "-m", "work")
	testutil.WriteFile(t, first.Worktree, "wip.txt", "wip\n")
	grader, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleGrader, hc.LabelJob: "00001", hc.LabelGrades: "00001/02",
	}})
	if err != nil {
		t.Fatal(err)
	}
	from := ticket.InProgress
	for _, to := range append(via, ticket.Failed) {
		d := ""
		if to == ticket.Failed {
			d = detail
		}
		actor := ticket.Rotor
		if to == ticket.Grading {
			actor = ticket.Worker
		}
		if _, _, err := job.Transition(e.root, job.Request{Serial: 1, From: from, To: to, Actor: actor, Detail: d}); err != nil {
			t.Fatal(err)
		}
		from = to
	}
	if _, _, err := job.Transition(e.root, job.Request{Serial: 1, From: ticket.Failed, To: ticket.Ready, Actor: ticket.Human,
		Edit: func(f *job.Job) error {
			if comments != "" {
				f.AppendSection(dispatch.CommentsHeading, comments)
			}
			return nil
		}}); err != nil {
		t.Fatal(err)
	}
	return first, grader
}

// gone reports whether the core no longer runs the terminal at addr.
func gone(t *testing.T, e *env, addr string) bool {
	t.Helper()
	term, err := e.core.Get(t.Context(), addr)
	return hc.IsKind(err, hc.KindNotFound) || (err == nil && !term.Live())
}

// A retried job resumes: its old worker and grader are closed, its review worktree removed, its
// branch's commits and its worktree's uncommitted changes kept, and its new worker is told why
// the job failed, the person's comments, the review report and the waiting feedback.
func TestResumeRetry(t *testing.T) {
	e := newEnv(t)
	first, grader := failAndRetry(t, e, []ticket.Status{ticket.Grading, ticket.Review},
		"changes requested after 2 review rounds sent back", "Use flock, not a pid file.")
	f := e.job(t)
	sha := testutil.Git(t, first.Worktree, "rev-parse", "HEAD")
	reviewWT := dispatch.ReviewWorktree(e.d.Config, 1, "tests")
	if err := e.d.AddReviewWorktree(t.Context(), f, reviewWT, sha); err != nil {
		t.Fatal(err)
	}
	e.must(ticket.SaveFeedback(e.root, feat1, "Fix TestLock."))
	report := filepath.Join(e.root, "state", "reports", "00001.json")

	res, err := e.d.ResumeJob(t.Context(), 1, report)
	if err != nil {
		t.Fatal(err)
	}
	if !gone(t, e, first.Terminal) || !gone(t, e, grader.Address) {
		t.Errorf("old worker %s or grader %s still running", first.Terminal, grader.Address)
	}
	if _, err := os.Stat(reviewWT); !os.IsNotExist(err) {
		t.Errorf("review worktree kept (%v)", err)
	}
	if res.Worktree != first.Worktree || res.Branch != first.Branch {
		t.Errorf("resumed in %s on %s, want %s on %s", res.Worktree, res.Branch, first.Worktree, first.Branch)
	}
	for _, name := range []string{"work.txt", "wip.txt"} {
		if _, err := os.Stat(filepath.Join(res.Worktree, name)); err != nil {
			t.Errorf("%s lost: %v", name, err)
		}
	}
	if got := testutil.Git(t, res.Worktree, "rev-parse", "HEAD"); got != sha {
		t.Errorf("HEAD = %s, want %s", got, sha)
	}
	if got := e.job(t); got.Status != ticket.InProgress || got.Worker != res.Terminal {
		t.Errorf("job = %s worker %q, want in-progress worker %s", got.Status, got.Worker, res.Terminal)
	}
	evs, err := events.Read(e.root)
	e.must(err)
	last := evs[len(evs)-1]
	if last.From != string(ticket.Ready) || last.To != string(ticket.InProgress) || !strings.HasPrefix(last.Detail, dispatch.ResumeDetail+" on "+first.Branch) {
		t.Errorf("last event = %+v", last)
	}
	sent := e.core.Sent(res.Terminal)
	if len(sent) != 1 {
		t.Fatalf("sent = %q", sent)
	}
	for _, want := range []string{
		"This job failed at review",
		"Why it failed: changes requested after 2 review rounds sent back",
		"the review report is " + report,
		"Use flock, not a pid file.",
		dispatch.RetryFeedbackNote + "\n\nFix TestLock.",
	} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("prompt lacks %q:\n%s", want, sent[0])
		}
	}
	if strings.Contains(sent[0], "The worker before you on this job died") {
		t.Errorf("a resume is no redispatch:\n%s", sent[0])
	}
	e.assertNothingCarried(t)
}

// A resume of a job failed anywhere but review names no report and keeps a shaping session.
func TestResumeRetryNotAtReview(t *testing.T) {
	e := newEnv(t)
	failAndRetry(t, e, []ticket.Status{ticket.Grading}, "needs revision after 3 attempts", "")
	shaper, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelJob: "00001",
	}})
	e.must(err)
	res, err := e.d.ResumeJob(t.Context(), 1, "/data/state/reports/00001.json")
	if err != nil {
		t.Fatal(err)
	}
	sent := e.core.Sent(res.Terminal)
	if len(sent) != 1 || !strings.Contains(sent[0], "This job failed at grading") || strings.Contains(sent[0], "review report") ||
		strings.Contains(sent[0], "## Comments") {
		t.Errorf("prompt = %q", sent)
	}
	if gone(t, e, shaper.Address) {
		t.Error("shaping session closed")
	}
}

// A resume that fails keeps the waiting feedback for the next try, and the job ready.
func TestResumeFailureKeepsFeedback(t *testing.T) {
	e := newEnv(t)
	failAndRetry(t, e, nil, "worker died", "")
	e.must(ticket.SaveFeedback(e.root, feat1, "Fix it."))
	e.d.Config.Worker.Prompt = "missing.md"
	if _, err := e.d.ResumeJob(t.Context(), 1, ""); err == nil {
		t.Fatal("want error")
	}
	if saved, _ := ticket.PendingFeedback(e.root, feat1); saved != "Fix it." {
		t.Errorf("feedback = %q", saved)
	}
	if f := e.job(t); f.Status != ticket.Ready {
		t.Errorf("job = %s", f.Status)
	}
}

// A resumed job whose worktree is gone gets it back on its branch.
func TestResumeWorktreeGone(t *testing.T) {
	e := newEnv(t)
	first, _ := failAndRetry(t, e, nil, "worker died", "")
	testutil.Git(t, e.root, "worktree", "remove", "--force", first.Worktree)
	res, err := e.d.ResumeJob(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, res.Worktree, "branch", "--show-current"); got != first.Branch {
		t.Errorf("worktree on %q, want %q", got, first.Branch)
	}
	if _, err := os.Stat(filepath.Join(res.Worktree, "work.txt")); err != nil {
		t.Errorf("branch's commits missing: %v", err)
	}
}

// A retried job whose branch is gone starts over: a fresh dispatch with no retry note.
func TestResumeBranchGone(t *testing.T) {
	e := newEnv(t)
	first, _ := failAndRetry(t, e, nil, "worker died", "")
	e.must(e.core.Finish(first.Terminal, 1))
	if _, err := e.d.Reap(t.Context(), 1, false); err != nil {
		t.Fatal(err)
	}
	e.must(ticket.SaveFeedback(e.root, feat1, "Stale."))
	res, err := e.d.ResumeJob(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(res.Worktree, "work.txt")); !os.IsNotExist(err) {
		t.Errorf("fresh branch has the old work (%v)", err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || strings.Contains(sent[0], "sent it back to be retried") || strings.Contains(sent[0], "Stale.") {
		t.Errorf("prompt = %q", sent)
	}
}

func TestSection(t *testing.T) {
	body := []byte("# T\n\n## Problem\n\nx\n\n## Comments\n\nTry A.\n\n```\n## not a heading\n```\n\n## Next\n\ny\n")
	if got, want := dispatch.Section(body, "Comments"), "Try A.\n\n```\n## not a heading\n```"; got != want {
		t.Errorf("Section = %q, want %q", got, want)
	}
	if got := dispatch.Section(body, "Missing"); got != "" {
		t.Errorf("Section(Missing) = %q", got)
	}
}
