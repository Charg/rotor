package review_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// view sets what gh pr view reports for the open PR.
func (p *checksProject) view(head, mergeable, state, decision string) {
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	p.gh.replies[viewCmd] = ghReply{out: `{"state": "OPEN", "headRefOid": "` + head + `", "mergeable": "` + mergeable +
		`", "mergeStateStatus": "` + state + `", "reviewDecision": "` + decision + `"}`}
}

// noChecks makes gh pr checks report none, as it does for a conflicted PR GitHub runs no CI on.
func (p *checksProject) noChecks() {
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	p.gh.replies[checksCmd] = ghReply{err: errors.New("no checks reported on the '" + branch + "' branch")}
}

// conflictOnMain makes origin/main change work.txt, which the feature's branch also adds.
func conflictOnMain(t *testing.T, repo string) {
	t.Helper()
	testutil.WriteFile(t, repo, "work.txt", "main's version\n")
	testutil.Git(t, repo, "add", "work.txt")
	testutil.Git(t, repo, "commit", "-q", "-m", "main changes work.txt")
	testutil.Git(t, repo, "push", "-q", "origin", "main")
}

// resubmit takes the bounced feature back to review with its PR, as the worker's next submit and a
// satisfied grading would.
func resubmit(t *testing.T, root string) {
	t.Helper()
	for _, step := range []struct {
		to    ticket.Status
		actor ticket.Actor
	}{{ticket.Grading, ticket.Worker}, {ticket.Review, ticket.Rotor}} {
		if _, _, err := feature.Transition(root, feature.Request{Serial: id1.Feature, To: step.to, Actor: step.actor,
			Edit: func(f *feature.Feature) error {
				f.SetPR(prURL)
				return nil
			}}); err != nil {
			t.Fatal(err)
		}
	}
}

// PR #33: conflicting with main, so GitHub runs no CI and gh reports no checks.
func TestConflictBouncesToWorker(t *testing.T) {
	p := newChecksProject(t, 1)
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	p.watch(t)

	f := status(t, p.cfg.Root)
	if f.Status != ticket.InProgress || f.PR != "" {
		t.Fatalf("status %s pr %q, want in-progress with the PR forgotten", f.Status, f.PR)
	}
	if f.Attempts != 1 {
		t.Fatalf("attempts %d: a conflict doesn't count against max_attempts", f.Attempts)
	}
	sent := p.core.Sent(p.worker)
	if len(sent) != 1 {
		t.Fatalf("worker sent %d messages", len(sent))
	}
	for _, want := range []string{
		"rotor: PR " + prURL + " conflicts with main and can't merge (PR round 1/3).",
		"conflicting files: work.txt.",
		"`git merge origin/main` into " + branch,
		"rotor feature submit",
	} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("message lacks %q:\n%s", want, sent[0])
		}
	}
	if strings.Contains(sent[0], "Before anything else") {
		t.Errorf("message asks to sync a branch rotor never updated:\n%s", sent[0])
	}
	if ev := lastEvent(t, p.cfg.Root); ev.From != "review" || ev.To != "in-progress" ||
		ev.Detail != "PR round 1/3: PR "+prURL+" conflicts with main" {
		t.Fatalf("event %+v", ev)
	}
	if p.count("run rerun") != 0 {
		t.Fatal("touched checks")
	}
}

func TestConflictUnknownWaits(t *testing.T) {
	for _, tc := range []struct{ mergeable, state string }{{"UNKNOWN", "UNKNOWN"}, {"UNKNOWN", "BLOCKED"}, {"MERGEABLE", "UNKNOWN"}} {
		p := newChecksProject(t, 0)
		p.view(head, tc.mergeable, tc.state, "")
		p.checks(list(check("test", "fail", firstFail)))
		if d := p.watch(t); d != "" {
			t.Fatalf("%v: detail %q", tc, d)
		}
		if p.count("pr checks") != 0 || p.count("run") != 0 {
			t.Fatalf("%v: acted while GitHub is still computing", tc)
		}
		if s := status(t, p.cfg.Root).Status; s != ticket.Review {
			t.Fatalf("%v: status %s", tc, s)
		}
	}
}

func TestBehindUpdatesBranchOncePerHead(t *testing.T) {
	p := newChecksProject(t, 0)
	p.gh.replies["pr update-branch "+prURL] = ghReply{}
	p.checks(list(check("test", "pending", "")))
	p.view(head, "MERGEABLE", "BEHIND", "")
	if d := p.watch(t); !strings.Contains(d, "updated its branch") || !strings.Contains(d, head[:7]) {
		t.Fatalf("detail %q", d)
	}
	// Still behind at the same head (GitHub hasn't caught up, or the update failed): no second update.
	if d := p.watch(t); d != "" {
		t.Fatalf("second pass detail %q", d)
	}
	if n := p.count("pr update-branch"); n != 1 {
		t.Fatalf("update-branch ran %d times, want 1", n)
	}
	p.view("fff9999", "MERGEABLE", "BEHIND", "")
	p.watch(t)
	if n := p.count("pr update-branch"); n != 2 {
		t.Fatalf("update-branch ran %d times, want 2: one per head", n)
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.Review {
		t.Fatalf("status %s", s)
	}
}

func TestBehindUpdateFailsOnce(t *testing.T) {
	p := newChecksProject(t, 0)
	p.gh.replies["pr update-branch "+prURL] = ghReply{err: errors.New("GraphQL: merge conflict between base and head")}
	p.checks(list(check("test", "pending", "")))
	p.view(head, "MERGEABLE", "BEHIND", "")
	if d := p.watch(t); !strings.Contains(d, "update-branch failed: GraphQL") {
		t.Fatalf("detail %q", d)
	}
	p.watch(t)
	if n := p.count("pr update-branch"); n != 1 {
		t.Fatalf("update-branch ran %d times, want 1", n)
	}
}

// The board dies after the message is sent but before the feature moves: the restart moves it
// without sending again.
func TestConflictRestartAfterSend(t *testing.T) {
	p := newChecksProject(t, 0)
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	writeRecord(t, p.cfg.Root, `{"round": 0, "reason": "conflict", "sent": true}`)
	p.watch(t)
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Fatalf("sent again after a restart: %q", got)
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
}

func TestConflictWorkerGoneParksFeedback(t *testing.T) {
	p := newChecksProject(t, 0)
	if err := p.core.Finish(p.worker, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.core.Kill(t.Context(), p.worker); err != nil {
		t.Fatal(err)
	}
	if err := p.core.Remove(t.Context(), p.worker); err != nil {
		t.Fatal(err)
	}
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	p.watch(t)
	fb, err := ticket.PendingFeedback(p.cfg.Root, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fb, "conflicts with main") || !strings.Contains(fb, "work.txt") {
		t.Fatalf("saved feedback %q", fb)
	}
	if ev := lastEvent(t, p.cfg.Root); !strings.Contains(ev.Detail, "feedback saved") {
		t.Fatalf("event %+v", ev)
	}
}

// Each resubmission that still conflicts is a new PR round; past max_pr_rounds the feature fails,
// and max_attempts is never touched.
func TestConflictRoundsCapped(t *testing.T) {
	p := newChecksProject(t, 0)
	p.cfg.MaxPRRounds = 2
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	for round := 1; round <= 2; round++ {
		p.watch(t)
		f := status(t, p.cfg.Root)
		if f.Status != ticket.InProgress || f.Attempts != 0 {
			t.Fatalf("round %d: status %s attempts %d", round, f.Status, f.Attempts)
		}
		resubmit(t, p.cfg.Root)
	}
	p.watch(t)
	f := status(t, p.cfg.Root)
	if f.Status != ticket.Failed || f.Attempts != 0 {
		t.Fatalf("status %s attempts %d, want failed with attempts untouched", f.Status, f.Attempts)
	}
	if ev := lastEvent(t, p.cfg.Root); !strings.Contains(ev.Detail, prURL) || !strings.Contains(ev.Detail, "conflicts with main") ||
		!strings.Contains(ev.Detail, "max_pr_rounds 2") {
		t.Fatalf("event %+v", ev)
	}
	if got := p.core.Sent(p.worker); len(got) != 2 || !strings.Contains(got[1], "PR round 2/2") {
		t.Fatalf("worker sent %q", got)
	}
}

// After gh pr update-branch, the PR branch is ahead of the worker's: a bounce tells it to merge
// that in first, or its next push is refused.
func TestBounceAfterUpdateTellsWorkerToSync(t *testing.T) {
	p := newChecksProject(t, 0)
	root := p.cfg.Root
	testutil.Git(t, root, "push", "-q", "origin", branch)
	// Stand in for gh pr update-branch: a merge commit on the remote branch only.
	testutil.Git(t, root, "checkout", "-q", branch)
	testutil.Git(t, root, "commit", "-q", "--allow-empty", "-m", "Merge main into "+branch)
	testutil.Git(t, root, "push", "-q", "origin", branch)
	testutil.Git(t, root, "reset", "-q", "--hard", "HEAD~1")
	testutil.Git(t, root, "checkout", "-q", "main")
	conflictOnMain(t, root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	p.watch(t)
	sent := p.core.Sent(p.worker)
	if len(sent) != 1 || !strings.Contains(sent[0], "`git merge origin/"+branch+"`") {
		t.Fatalf("worker sent %q", sent)
	}
}

// writeRecord writes feature 00001's merge record.
func writeRecord(t *testing.T, root, body string) {
	t.Helper()
	path := review.MergeRecordPath(root, id1)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
