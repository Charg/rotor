package merge_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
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

// compareCmd is the compare API call that says how far the PR's head is behind its base.
const compareCmd = "api --hostname github.com repos/o/r/compare/"

// upToDate is the compare API's (trimmed) reply for a PR whose head has every base commit.
const upToDate = `{"behind_by": 0, "base_commit": {"sha": "base000"}}`

// behindBy sets the compare API's reply: head is n commits behind the base at tip.
func (p *checksProject) behindBy(n int, tip string) {
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	p.gh.replies[compareCmd] = ghReply{out: fmt.Sprintf(`{"behind_by": %d, "base_commit": {"sha": %q}}`, n, tip)}
}

// noChecks makes gh pr checks report none, as it does for a conflicted PR GitHub runs no CI on.
func (p *checksProject) noChecks() {
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	p.gh.replies[checksCmd] = ghReply{err: errors.New("no checks reported on the '" + branch + "' branch")}
}

// conflictOnMain makes origin/main change work.txt, which the job's branch also adds.
func conflictOnMain(t *testing.T, repo string) {
	t.Helper()
	testutil.WriteFile(t, repo, "work.txt", "main's version\n")
	testutil.Git(t, repo, "add", "work.txt")
	testutil.Git(t, repo, "commit", "-q", "-m", "main changes work.txt")
	testutil.Git(t, repo, "push", "-q", "origin", "main")
}

// resubmit takes the bounced job back to review with its PR, as the worker's next submit and a
// satisfied grading would.
func resubmit(t *testing.T, root string) {
	t.Helper()
	for _, step := range []struct {
		to    ticket.Status
		actor ticket.Actor
	}{{ticket.Grading, ticket.Worker}, {ticket.Merging, ticket.Rotor}} {
		if _, _, err := job.Transition(root, job.Request{Serial: id1.Job, To: step.to, Actor: step.actor,
			Edit: func(f *job.Job) error {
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

	f := status(t, p.cfg.Data)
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
		"rotor job submit",
	} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("message lacks %q:\n%s", want, sent[0])
		}
	}
	if strings.Contains(sent[0], "Before anything else") {
		t.Errorf("message asks to sync a branch rotor never updated:\n%s", sent[0])
	}
	if ev := lastEvent(t, p.cfg.Data); ev.From != "merging" || ev.To != "in-progress" ||
		ev.Detail != "PR round 1/3: PR "+prURL+" conflicts with main" {
		t.Fatalf("event %+v", ev)
	}
	if p.count("run rerun") != 0 {
		t.Fatal("touched checks")
	}
}

// Every send-back from merging names the active jobs whose declared touches overlap the job's
// (a diff_holds release let them start) and their touches; with none the message is unchanged.
func TestBounceNamesReleasedJobs(t *testing.T) {
	const note = "rotor started these jobs, whose touches overlap yours"
	bounces := map[string]func(t *testing.T, p *checksProject){
		"conflict": func(t *testing.T, p *checksProject) {
			conflictOnMain(t, p.cfg.Root)
			p.view(head, "CONFLICTING", "DIRTY", "")
			p.noChecks()
		},
		"review": func(t *testing.T, p *checksProject) {
			p.view(head, "MERGEABLE", "BLOCKED", "CHANGES_REQUESTED")
			p.checks(list(check("test", "pass", firstFail)))
			p.reviews(t, []cannedReview{{"R1", "carol", "Please rename the flag.", head}}, nil)
		},
		"checks": func(t *testing.T, p *checksProject) {
			p.checks(list(check("test", "fail", firstFail)))
			p.watch(t)
			p.checks(list(check("test", "fail", laterFail)))
		},
	}
	for name, setup := range bounces {
		for _, released := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s released %v", name, released), func(t *testing.T) {
				p := newChecksProject(t, 1)
				data := p.cfg.Data
				p.cfg.SharedTouches = []string{"config.go"}
				testutil.WriteFile(t, data, "jobs/feat-00001/issues/01-t1.md",
					"---\ntitle: T1\nstatus: done\ntouches: [\"internal/actions/**\", \"config.go\"]\n---\n\n# 01\n")
				other := func(serial int, status ticket.Status, touches string) {
					dir := fmt.Sprintf("jobs/other%d-%05d/", serial, serial)
					testutil.WriteFile(t, data, dir+"spec.md", fmt.Sprintf("---\nstatus: %s\n---\n# Other %d\n", status, serial))
					testutil.WriteFile(t, data, dir+"issues/01-t1.md", "---\ntitle: T1\nstatus: ready\ntouches: ["+touches+"]\n---\n\n# 01\n")
				}
				other(2, ticket.Done, `"internal/actions/a.go"`)
				other(3, ticket.InProgress, `"docs/**", "config.go"`)
				if released {
					other(4, ticket.InProgress, `"internal/actions/x/**", "cmd/y.go"`)
				}
				setup(t, p)
				p.watch(t)

				sent := p.core.Sent(p.worker)
				if len(sent) != 1 {
					t.Fatalf("worker sent %d messages", len(sent))
				}
				msg := sent[0]
				if !released {
					if strings.Contains(msg, note) {
						t.Fatalf("message names released jobs when there are none:\n%s", msg)
					}
					return
				}
				for _, want := range []string{note, "- 00004 Other 4: `internal/actions/x/**`, `cmd/y.go`", "rotor concern"} {
					if !strings.Contains(msg, want) {
						t.Errorf("message lacks %q:\n%s", want, msg)
					}
				}
				for _, gone := range []string{"00002", "00003"} {
					if strings.Contains(msg, gone) {
						t.Errorf("message names %s, which isn't active or doesn't overlap:\n%s", gone, msg)
					}
				}
			})
		}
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
		if s := status(t, p.cfg.Data).Status; s != ticket.Merging {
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
	if s := status(t, p.cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s", s)
	}
}

// A base that doesn't require up-to-date branches never says BEHIND: the compare API does.
func TestBehindByCompareUpdatesOncePerHeadAndBase(t *testing.T) {
	p := newChecksProject(t, 0)
	p.gh.replies["pr update-branch "+prURL] = ghReply{}
	p.checks(list(check("test", "pending", "")))
	p.view(head, "MERGEABLE", "CLEAN", "")
	p.behindBy(2, "base111")
	if d := p.watch(t); !strings.Contains(d, "updated its branch") {
		t.Fatalf("detail %q", d)
	}
	if n := p.count("pr update-branch"); n != 1 {
		t.Fatalf("update-branch ran %d times, want 1", n)
	}
	c := p.gh.called(compareCmd)
	if want := []string{"api", "--hostname", "github.com", "repos/o/r/compare/main..." + head}; len(c) < len(want) || !slices.Equal(c[:len(want)], want) {
		t.Fatalf("compare call %q, want it to start %q", c, want)
	}
	// Same head, same base tip: no second update.
	if d := p.watch(t); d != "" {
		t.Fatalf("second pass detail %q", d)
	}
	if n := p.count("pr update-branch"); n != 1 {
		t.Fatalf("update-branch ran %d times at the same head and base, want 1", n)
	}
	// Another job landed: the base moved on, so one more update.
	p.behindBy(3, "base222")
	p.watch(t)
	p.watch(t)
	if n := p.count("pr update-branch"); n != 2 {
		t.Fatalf("update-branch ran %d times, want 2: one per head and base", n)
	}
}

func TestUpToDateByCompareNoUpdate(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "pending", "")))
	p.view(head, "MERGEABLE", "CLEAN", "")
	if d := p.watch(t); d != "" {
		t.Fatalf("detail %q", d)
	}
	if n := p.count("pr update-branch"); n != 0 {
		t.Fatalf("update-branch ran %d times for an up-to-date PR", n)
	}
}

// A compare that fails is logged once per head and the PR counts as not behind; the checks are
// still watched.
func TestCompareFailsLoggedOnce(t *testing.T) {
	p := newChecksProject(t, 0)
	p.gh.replies[compareCmd] = ghReply{err: errors.New("HTTP 404: Not Found\nmore")}
	p.checks(list(check("test", "pending", "")))
	p.view(head, "MERGEABLE", "CLEAN", "")
	if d := p.watch(t); !strings.Contains(d, "couldn't tell whether PR "+prURL+" is behind") || !strings.Contains(d, "HTTP 404: Not Found") {
		t.Fatalf("detail %q", d)
	}
	if d := p.watch(t); d != "" {
		t.Fatalf("second pass detail %q", d)
	}
	if n := p.count("pr update-branch"); n != 0 {
		t.Fatalf("update-branch ran %d times", n)
	}
	if n := p.count(checksCmd); n != 2 {
		t.Fatalf("checks read %d times, want 2", n)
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

// The board dies after the message is sent but before the job moves: the restart moves it
// without sending again.
func TestConflictRestartAfterSend(t *testing.T) {
	p := newChecksProject(t, 0)
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	writeRecord(t, p.cfg.Data, `{"round": 0, "reason": "conflict", "sent": true}`)
	p.watch(t)
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Fatalf("sent again after a restart: %q", got)
	}
	if s := status(t, p.cfg.Data).Status; s != ticket.InProgress {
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
	fb, err := ticket.PendingFeedback(p.cfg.Data, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fb, "conflicts with main") || !strings.Contains(fb, "work.txt") {
		t.Fatalf("saved feedback %q", fb)
	}
	if ev := lastEvent(t, p.cfg.Data); !strings.Contains(ev.Detail, "feedback saved") {
		t.Fatalf("event %+v", ev)
	}
}

// Each resubmission that still conflicts is a new PR round; past max_pr_rounds the job fails,
// and max_attempts is never touched.
func TestConflictRoundsCapped(t *testing.T) {
	p := newChecksProject(t, 0)
	p.cfg.MaxPRRounds = 2
	conflictOnMain(t, p.cfg.Root)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	for round := 1; round <= 2; round++ {
		p.watch(t)
		f := status(t, p.cfg.Data)
		if f.Status != ticket.InProgress || f.Attempts != 0 {
			t.Fatalf("round %d: status %s attempts %d", round, f.Status, f.Attempts)
		}
		resubmit(t, p.cfg.Data)
	}
	p.watch(t)
	f := status(t, p.cfg.Data)
	if f.Status != ticket.Failed || f.Attempts != 0 {
		t.Fatalf("status %s attempts %d, want failed with attempts untouched", f.Status, f.Attempts)
	}
	if ev := lastEvent(t, p.cfg.Data); !strings.Contains(ev.Detail, prURL) || !strings.Contains(ev.Detail, "conflicts with main") ||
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

// writeRecord writes job 00001's merge record.
func writeRecord(t *testing.T, root, body string) {
	t.Helper()
	path := merge.MergeRecordPath(root, id1)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// localConflictProject is a merge_policy local project whose job's branch conflicts with main on
// work.txt, its worker idle in a fake core.
func localConflictProject(t *testing.T) (config.Config, *hctest.Fake, string) {
	t.Helper()
	core := hctest.New()
	w, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelRole: hc.RoleWorker}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(w.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	cfg := project(t, config.MergeLocal, ticket.Merging, `worker: "`+w.Address+`"`)
	testutil.WriteFile(t, cfg.Root, "work.txt", "main's own\n")
	testutil.Git(t, cfg.Root, "add", "work.txt")
	testutil.Git(t, cfg.Root, "commit", "-q", "-m", "main's work")
	return cfg, core, w.Address
}

// A conflicting local accept leaves the job in merging; the merge watcher's next pass sends it
// back to its worker, once, as a PR round.
func TestLocalConflictBouncesToWorker(t *testing.T) {
	cfg, core, worker := localConflictProject(t)
	ctx := t.Context()
	for range 2 {
		_, err := merge.MergeLocal(ctx, gitx.Git{}, cfg, id1, true)
		if _, ok := errors.AsType[*merge.LocalConflictError](err); !ok {
			t.Fatalf("MergeLocal = %v, want a conflict", err)
		}
	}
	if s := status(t, cfg.Data).Status; s != ticket.Merging {
		t.Fatalf("status %s, want merging", s)
	}
	evs, err := events.Read(cfg.Data)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || !strings.Contains(evs[0].Detail, "conflicts with main on work.txt") {
		t.Fatalf("events %+v, want the conflict logged once", evs)
	}

	w := &merge.Watcher{Config: cfg, Git: gitx.Git{}, Core: core}
	if _, err := w.WatchMerge(ctx, id1); err != nil {
		t.Fatal(err)
	}
	f := status(t, cfg.Data)
	if f.Status != ticket.InProgress {
		t.Fatalf("status %s, want in-progress", f.Status)
	}
	sent := core.Sent(worker)
	if len(sent) != 1 {
		t.Fatalf("worker got %d messages", len(sent))
	}
	for _, want := range []string{
		"rotor: merging " + branch + " into main conflicts, so the job couldn't be accepted (round 1/3 of max_pr_rounds).",
		"conflicting files: work.txt.",
		"`git merge main` into " + branch,
	} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("message lacks %q:\n%s", want, sent[0])
		}
	}
	if ev := lastEvent(t, cfg.Data); ev.From != "merging" || ev.To != "in-progress" ||
		ev.Detail != "PR round 1/3: merging "+branch+" into main conflicts on work.txt" {
		t.Fatalf("event %+v", ev)
	}

	// Back in merging with the same branch: the old conflict sends nothing more.
	if _, _, err := job.Transition(cfg.Data, job.Request{Serial: id1.Job, To: ticket.Grading, Actor: ticket.Worker}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := job.Transition(cfg.Data, job.Request{Serial: id1.Job, To: ticket.Merging, Actor: ticket.Rotor}); err != nil {
		t.Fatal(err)
	}
	detail, err := w.WatchMerge(ctx, id1)
	if err != nil || !strings.Contains(detail, merge.AwaitingLocal) {
		t.Fatalf("WatchMerge = %q, %v; want the awaiting notice", detail, err)
	}
	if got := core.Sent(worker); len(got) != 1 || status(t, cfg.Data).Status != ticket.Merging {
		t.Fatalf("worker got %d messages, status %s", len(got), status(t, cfg.Data).Status)
	}
}

// A conflict with max_pr_rounds used up fails the job.
func TestLocalConflictFailsPastMaxPRRounds(t *testing.T) {
	cfg, core, worker := localConflictProject(t)
	cfg.MaxPRRounds = 1
	if err := events.Append(cfg.Data, events.Event{Ticket: id1.String(), From: "merging", To: "in-progress", Actor: "rotor",
		Detail: "PR round 1/1: an earlier conflict"}); err != nil {
		t.Fatal(err)
	}
	cfg.LocalSquash = true // a squash conflicts the same way, with nothing to confirm
	if _, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false); err == nil {
		t.Fatal("MergeLocal: want a conflict")
	}
	if _, err := (&merge.Watcher{Config: cfg, Git: gitx.Git{}, Core: core}).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Data).Status; s != ticket.Failed {
		t.Fatalf("status %s, want failed", s)
	}
	if got := core.Sent(worker); len(got) != 0 {
		t.Fatalf("worker got %q", got)
	}
}
