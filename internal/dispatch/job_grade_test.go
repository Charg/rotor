package dispatch_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// Revision feedback its dead worker never got goes into the next job worker's first prompt,
// once.
func TestRedispatchJobHandsOverFeedback(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	e.must(ticket.SaveFeedback(e.root, feat1, "rotor: revision attempt 1/3.\n\n## 00001/02: Wire up\n\nfix it"))
	e.must(e.core.Finish(first.Terminal, 1))

	res, err := e.d.RedispatchJob(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 ||
		!strings.Contains(sent[0], dispatch.LostFeedbackNote+"\n\nrotor: revision attempt 1/3.\n\n## 00001/02: Wire up\n\nfix it") {
		t.Errorf("first prompt = %q", sent)
	}
	if fb, _ := ticket.PendingFeedback(e.root, feat1); fb != "" {
		t.Errorf("feedback still waiting: %q", fb)
	}
	if to, _ := ticket.SendingTo(ticket.FeedbackPath(e.root, feat1)); to != "" {
		t.Errorf("feedback still marked for %s", to)
	}
}

// A fresh dispatch drops feedback left from an earlier run of the job.
func TestDispatchJobDropsStaleFeedback(t *testing.T) {
	e := newEnv(t)
	e.must(ticket.SaveFeedback(e.root, feat1, "old feedback"))
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || strings.Contains(sent[0], "old feedback") {
		t.Errorf("first prompt = %q", sent)
	}
	if fb, _ := ticket.PendingFeedback(e.root, feat1); fb != "" {
		t.Errorf("stale feedback kept: %q", fb)
	}
}

// Reaping a job removes its worker and its tickets' graders, their tabs, its worktree and its
// branch, and leaves other jobs' terminals alone.
func TestReapJob(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleGrader, hc.LabelJob: "00001", hc.LabelGrades: "00001/02",
	}})
	e.must(err)
	other, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00002",
	}})
	e.must(err)

	if _, err := e.d.Reap(t.Context(), 1, false); err == nil || !strings.Contains(err.Error(), "job 00001 is in-progress") {
		t.Fatalf("reap of an in-progress feature without force: %v", err)
	}

	if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got.Terminals)
	want := []string{g.Address, res.Terminal}
	slices.Sort(want)
	if !slices.Equal(got.Terminals, want) || got.Worktree != res.Worktree || got.Branch != res.Branch {
		t.Errorf("reap = %+v, want terminals %q, worktree %s, branch %s", got, want, res.Worktree, res.Branch)
	}
	if res.TabID != "" && !slices.Contains(got.Tabs, res.TabID) {
		t.Errorf("tabs = %q, want %s", got.Tabs, res.TabID)
	}
	if _, err := os.Stat(res.Worktree); !os.IsNotExist(err) {
		t.Errorf("worktree left: %v", err)
	}
	if _, err := e.core.Get(t.Context(), other.Address); err != nil {
		t.Errorf("another feature's worker was reaped: %v", err)
	}
	if rec, _ := dispatch.LoadRecord(e.root, feat1); rec.Terminal != "" {
		t.Errorf("record left: %+v", rec)
	}
}

// Reaping a done spike removes its worktree and deletes its branch although the branch's prototype
// commits were never merged.
func TestReapDoneSpikeDeletesUnmergedBranch(t *testing.T) {
	e := newEnv(t)
	e.must(os.RemoveAll(filepath.Join(e.root, ".scratch/rotor-00001/issues")))
	testutil.WriteFile(t, e.root, ".scratch/rotor-00001/spec.md",
		"---\nstatus: ready\nkind: spike\n---\n# rotor-00001 - Can we?\n\n## Questions\n\n1. Can we?\n")
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	// The worker is told where its prototypes are kept: the spike's directory in the main checkout.
	kept := filepath.Join(e.root, ".scratch/rotor-00001/prototypes")
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 || !strings.Contains(sent[0], kept+"/<repo path>") {
		t.Errorf("spike worker prompt lacks the prototypes path %s: %q", kept, sent)
	}
	testutil.Git(t, res.Worktree, "commit", "-q", "--allow-empty", "-m", "prototype")
	if out := testutil.Git(t, e.root, "branch", "--no-merged", "main", "--list", res.Branch); !strings.Contains(out, res.Branch) {
		t.Fatalf("branch %s has no unmerged commit: %q", res.Branch, out)
	}
	for _, step := range []struct {
		to    ticket.Status
		actor ticket.Actor
	}{{ticket.Grading, ticket.Worker}, {ticket.Done, ticket.Rotor}} {
		if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: step.to, Actor: step.actor}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Worktree != res.Worktree || got.Branch != res.Branch {
		t.Errorf("reap = %+v, want worktree %s, branch %s", got, res.Worktree, res.Branch)
	}
	if _, err := os.Stat(res.Worktree); !os.IsNotExist(err) {
		t.Errorf("worktree left: %v", err)
	}
	if out := testutil.Git(t, e.root, "branch", "--list", res.Branch); out != "" {
		t.Errorf("branch left: %q", out)
	}
}
