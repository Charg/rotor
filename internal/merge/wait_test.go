package merge_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// dependency writes job 00002, which job 00001 merges after, in status.
func dependency(t *testing.T, data string, status ticket.Status) {
	t.Helper()
	testutil.WriteFile(t, data, "jobs/dep-00002/spec.md", "---\nstatus: "+string(status)+"\n---\n# Upstream\n")
}

// newWaitingProject is newChecksProject for a job that merges after 00002, which is merging.
func newWaitingProject(t *testing.T, attempts int) *checksProject {
	t.Helper()
	p := newChecksProject(t, attempts)
	writeJob(t, p.cfg.Data, ticket.Merging, `pr: "`+prURL+`"`, fmt.Sprintf("attempts: %d", attempts),
		`worker: "`+p.worker+`"`, `merges_after: ["00002"]`)
	dependency(t, p.cfg.Data, ticket.Merging)
	return p
}

func TestWaitingHoldsFailingChecks(t *testing.T) {
	p := newWaitingProject(t, 1)
	p.checks(list(check("test", "fail", firstFail)))
	if d := p.watch(t); d != "waiting on 00002" {
		t.Fatalf("detail %q, want the wait logged", d)
	}
	p.checks(list(check("test", "fail", laterFail)))
	if d := p.watch(t); d != "" {
		t.Fatalf("detail %q, want the wait logged once", d)
	}
	if n := p.count("run rerun"); n != 0 {
		t.Fatalf("reruns %d while waiting", n)
	}
	f := status(t, p.cfg.Data)
	if f.Status != ticket.Merging || f.Attempts != 1 || f.PR != prURL {
		t.Fatalf("status %s attempts %d pr %q, want held in merging", f.Status, f.Attempts, f.PR)
	}
	if sent := p.core.Sent(p.worker); len(sent) != 0 {
		t.Fatalf("worker sent %q while waiting", sent)
	}
}

// Once the job it waits on is done, the failed checks rerun once (not again after a restart),
// and a later failure goes back to the worker as usual.
func TestWaitEndsRerunsOnce(t *testing.T) {
	p := newWaitingProject(t, 1)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	dependency(t, p.cfg.Data, ticket.Done)
	d := p.watch(t)
	if !strings.Contains(d, "00002 done: rerunning failed checks") || !strings.Contains(d, "rerunning failed jobs once") {
		t.Fatalf("detail %q", d)
	}
	if n := p.count(rerunCmd); n != 1 {
		t.Fatalf("reruns %d, want 1", n)
	}
	if d := p.watch(t); d != "" {
		t.Fatalf("detail after restart %q", d)
	}
	if n := p.count(rerunCmd); n != 1 {
		t.Fatalf("reruns %d after a restart, want 1", n)
	}
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	f := status(t, p.cfg.Data)
	if f.Status != ticket.InProgress || f.Attempts != 2 {
		t.Fatalf("status %s attempts %d, want sent back", f.Status, f.Attempts)
	}
}

// A job already rerun at this head before it started waiting still gets its post-wait rerun.
func TestWaitEndsRerunsAfterEarlierRerun(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t) // reran, not waiting yet
	writeJob(t, p.cfg.Data, ticket.Merging, `pr: "`+prURL+`"`, `worker: "`+p.worker+`"`, `merges_after: ["00002"]`)
	dependency(t, p.cfg.Data, ticket.Merging)
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	if f := status(t, p.cfg.Data); f.Status != ticket.Merging {
		t.Fatalf("status %s, want held", f.Status)
	}
	dependency(t, p.cfg.Data, ticket.Done)
	p.watch(t)
	if n := p.count(rerunCmd); n != 2 {
		t.Fatalf("reruns %d, want a second one after the wait", n)
	}
}

func TestWaitingConflictStillBounces(t *testing.T) {
	p := newWaitingProject(t, 0)
	p.view(head, "CONFLICTING", "DIRTY", "")
	p.noChecks()
	p.watch(t)
	f := status(t, p.cfg.Data)
	if f.Status != ticket.InProgress || f.Attempts != 0 {
		t.Fatalf("status %s attempts %d, want a PR round", f.Status, f.Attempts)
	}
	if ev := lastEvent(t, p.cfg.Data); !strings.HasPrefix(ev.Detail, "PR round 1/") {
		t.Fatalf("event %q", ev.Detail)
	}
}

func TestWaitingNoStall(t *testing.T) {
	p := newWaitingProject(t, 0)
	p.view(head, "MERGEABLE", "BLOCKED", "")
	p.checks(list(check("test", "fail", firstFail)))
	for _, after := range []time.Duration{0, 7 * time.Hour, 30 * time.Hour} {
		p.now = stallT0.Add(after)
		p.watch(t)
	}
	if got := stalls(t, p.cfg.Data); len(got) != 0 {
		t.Fatalf("stalled while waiting: %+v", got)
	}
	dependency(t, p.cfg.Data, ticket.Done)
	p.checks(list(check("test", "pass", laterFail)))
	p.now = stallT0.Add(31 * time.Hour) // the clock starts here
	p.watch(t)
	p.now = stallT0.Add(36 * time.Hour)
	p.watch(t)
	if got := stalls(t, p.cfg.Data); len(got) != 0 {
		t.Fatalf("stalled %s after the wait ended: %+v", 5*time.Hour, got)
	}
	p.now = stallT0.Add(37 * time.Hour)
	p.watch(t)
	if got := stalls(t, p.cfg.Data); len(got) != 1 {
		t.Fatalf("stalls %d, want 1 once stall_after passed since the wait ended", len(got))
	}
}

func TestWaitingHoldsAutoMerge(t *testing.T) {
	cfg := project(t, config.MergeAuto, ticket.Merging, `merges_after: ["00002"]`)
	withRemote(t, cfg.Root)
	dependency(t, cfg.Data, ticket.Merging)
	gh := &fakeGH{replies: map[string]ghReply{
		listCmd:                                  {out: "[]"},
		"pr create":                              {out: prURL + "\n"},
		viewRepo:                                 {out: `{"url":"https://github.com/o/r"}`},
		rulesCmd:                                 {out: withRules},
		"pr merge " + prURL + " --auto --squash": {},
		viewCmd:                                  {out: `{"state": "OPEN", "headRefOid": "` + head + `", "mergeable": "MERGEABLE", "mergeStateStatus": "BLOCKED"}`},
		checksCmd:                                {out: list(check("test", "pass", firstFail))},
		graphqlCmd:                               {out: noReviews},
	}}
	w := watcher(cfg, gh)
	if _, err := w.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if gh.called("pr merge") != nil {
		t.Fatal("auto-merge enabled while waiting")
	}
	if ev := lastEvent(t, cfg.Data); !strings.Contains(ev.Detail, "auto-merge waits for 00002") {
		t.Fatalf("event %q", ev.Detail)
	}
	if _, err := w.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if gh.called("pr merge") != nil {
		t.Fatal("auto-merge enabled while waiting")
	}
	dependency(t, cfg.Data, ticket.Done)
	d, err := w.WatchMerge(t.Context(), id1)
	if err != nil {
		t.Fatal(err)
	}
	if gh.called("pr merge") == nil || !strings.Contains(d, "auto-merge enabled") {
		t.Fatalf("detail %q: want auto-merge enabled once the wait ends", d)
	}
	if n := gh.count("pr merge"); n != 1 {
		t.Fatalf("pr merge %d times", n)
	}
	if _, err := w.WatchMerge(t.Context(), id1); err != nil || gh.count("pr merge") != 1 {
		t.Fatalf("pr merge %d times after another pass (%v), want 1", gh.count("pr merge"), err)
	}
}

func TestWaitingRefusesLocalMerge(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging, `merges_after: ["00002"]`)
	dependency(t, cfg.Data, ticket.Failed)
	_, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, true)
	var wait *merge.WaitError
	if !errors.As(err, &wait) || !strings.Contains(err.Error(), "merges after 00002") {
		t.Fatalf("MergeLocal = %v, want a WaitError", err)
	}
	if f := status(t, cfg.Data); f.Status != ticket.Merging {
		t.Fatalf("status %s", f.Status)
	}
	d, err := watcher(cfg, &fakeGH{}).WatchMerge(t.Context(), id1)
	if err != nil || d != "waiting on 00002" {
		t.Fatalf("WatchMerge = %q, %v; want the wait, not the local-merge notice", d, err)
	}
	dependency(t, cfg.Data, ticket.Done)
	d, err = watcher(cfg, &fakeGH{}).WatchMerge(t.Context(), id1)
	if err != nil || !strings.Contains(d, "00002 done") || !strings.Contains(d, merge.AwaitingLocal) {
		t.Fatalf("WatchMerge = %q, %v; want the wait's end and the notice", d, err)
	}
	if _, err := merge.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, true); err != nil {
		t.Fatal(err)
	}
}

func TestWaitingOn(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging, `merges_after: ["00002", "00003", "00004"]`)
	dependency(t, cfg.Data, ticket.Done)
	testutil.WriteFile(t, cfg.Data, "jobs/three-00003/spec.md", "---\nstatus: review\n---\n# Three\n")
	got, err := merge.WaitingOn(cfg.Data, status(t, cfg.Data))
	if err != nil || merge.WaitingText(got) != "00003, 00004" {
		t.Fatalf("WaitingOn = %v, %v; want 00003 and the missing 00004", got, err)
	}
}

// A superseded job in merges_after holds the merge until all its replacements are done.
func TestWaitingOnSuperseded(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging, `merges_after: ["00002"]`)
	testutil.WriteFile(t, cfg.Data, "jobs/two-00002/spec.md", "---\nstatus: superseded\nsuperseded_by: [\"00005\", \"00006\"]\n---\n# Two\n")
	testutil.WriteFile(t, cfg.Data, "jobs/five-00005/spec.md", "---\nstatus: done\n---\n# Five\n")
	testutil.WriteFile(t, cfg.Data, "jobs/six-00006/spec.md", "---\nstatus: merging\n---\n# Six\n")
	if got, err := merge.WaitingOn(cfg.Data, status(t, cfg.Data)); err != nil || merge.WaitingText(got) != "00002" {
		t.Fatalf("WaitingOn = %v, %v; want 00002 while 00006 isn't done", got, err)
	}
	testutil.WriteFile(t, cfg.Data, "jobs/six-00006/spec.md", "---\nstatus: done\n---\n# Six\n")
	if got, err := merge.WaitingOn(cfg.Data, status(t, cfg.Data)); err != nil || len(got) != 0 {
		t.Fatalf("WaitingOn = %v, %v; want nothing once its replacements are done", got, err)
	}
}
