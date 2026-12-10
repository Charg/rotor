package merge_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

const (
	head      = "abc1234def"
	viewCmd   = "pr view " + prURL + " --json state,headRefOid"
	checksCmd = "pr checks " + prURL + " --required --json "
	rerunCmd  = "run rerun 111 --failed"
	logCmd    = "run view 111 --log-failed"
	runLink   = "https://github.com/o/r/actions/runs/111/job/222"
	firstFail = "2026-12-01T10:00:00Z"
	laterFail = "2026-12-01T10:20:00Z"
)

// checksProject is a merging job with an open PR, worked by a live, idle worker in a fake core.
type checksProject struct {
	cfg    config.Config
	core   *hctest.Fake
	gh     *fakeGH
	worker string
	// now is the watcher's clock; zero means the real one.
	now time.Time
}

func newChecksProject(t *testing.T, attempts int) *checksProject {
	t.Helper()
	core := hctest.New()
	w, err := core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelRole: hc.RoleWorker}})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(w.Address, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
	cfg := project(t, config.MergeAuto, ticket.Merging,
		`pr: "`+prURL+`"`, fmt.Sprintf("attempts: %d", attempts), `worker: "`+w.Address+`"`)
	withRemote(t, cfg.Root)
	p := &checksProject{cfg: cfg, core: core, worker: w.Address, gh: &fakeGH{replies: map[string]ghReply{
		viewCmd: {out: `{"state": "OPEN", "headRefOid": "` + head + `"}`},
		// No reviews; see reviews.
		graphqlCmd: {out: noReviews},
		rerunCmd:   {},
		logCmd:     {out: "build\tstep\tline one\nbuild\tstep\tFAIL: TestThing (0.01s)\n"},
	}}}
	return p
}

// checks sets what gh pr checks reports.
func (p *checksProject) checks(out string) {
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	p.gh.replies[checksCmd] = ghReply{out: out}
}

// watch runs one pass of a fresh Watcher, as a restarted board would.
func (p *checksProject) watch(t *testing.T) string {
	t.Helper()
	w := &merge.Watcher{Config: p.cfg, Git: gitx.Git{}, GH: p.gh, Core: p.core}
	if !p.now.IsZero() {
		w.Now = func() time.Time { return p.now }
	}
	detail, err := w.WatchMerge(t.Context(), id1)
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

func (p *checksProject) count(prefix string) int {
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	n := 0
	for _, c := range p.gh.calls {
		if strings.HasPrefix(strings.Join(c, " "), prefix) {
			n++
		}
	}
	return n
}

func check(name, bucket, completed string) string {
	return fmt.Sprintf(`{"name": %q, "state": %q, "bucket": %q, "link": %q, "completedAt": %q, "workflow": "ci"}`,
		name, strings.ToUpper(bucket), bucket, runLink, completed)
}

func list(cs ...string) string { return "[" + strings.Join(cs, ", ") + "]" }

func TestChecksPendingDoesNothing(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "pending", "0001-01-01T00:00:00Z"), check("lint", "fail", firstFail)))
	if d := p.watch(t); d != "" {
		t.Fatalf("detail %q", d)
	}
	if p.count("run rerun") != 0 {
		t.Fatal("reran while checks are pending")
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s", s)
	}
}

func TestChecksPassingDoesNothing(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "pass", firstFail)))
	if d := p.watch(t); d != "" {
		t.Fatalf("detail %q", d)
	}
	if p.count("run") != 0 {
		t.Fatal("touched runs with checks passing")
	}
}

func TestChecksRerunThenPass(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "fail", firstFail), check("lint", "pass", firstFail)))
	d := p.watch(t)
	if !strings.Contains(d, "rerunning") || !strings.Contains(d, "test") || !strings.Contains(d, head[:7]) {
		t.Fatalf("detail %q", d)
	}
	if p.count(rerunCmd) != 1 {
		t.Fatalf("reruns %d", p.count(rerunCmd))
	}
	p.checks(list(check("test", "pass", laterFail), check("lint", "pass", firstFail)))
	if d := p.watch(t); d != "" {
		t.Fatalf("detail after pass %q", d)
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s, want review", s)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Fatalf("worker sent %q", got)
	}
}

func TestChecksRestartBetweenRerunAndResult(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	// The rerun hasn't reported yet: gh still shows the old failure, and then the rerun pending.
	for _, out := range []string{list(check("test", "fail", firstFail)), list(check("test", "pending", ""))} {
		p.checks(out)
		if d := p.watch(t); d != "" {
			t.Fatalf("detail %q", d)
		}
	}
	if p.count("run rerun") != 1 {
		t.Fatalf("reruns %d, want 1", p.count("run rerun"))
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s", s)
	}
}

func TestChecksFailTwiceBounces(t *testing.T) {
	p := newChecksProject(t, 1)
	p.checks(list(check("test", "fail", firstFail), check("lint", "pass", firstFail)))
	p.watch(t)
	p.checks(list(check("test", "fail", laterFail), check("lint", "pass", firstFail)))
	p.watch(t)

	if p.count("run rerun") != 1 {
		t.Fatalf("reruns %d, want 1", p.count("run rerun"))
	}
	tk := status(t, p.cfg.Root)
	if tk.Status != ticket.InProgress || tk.Attempts != 2 {
		t.Fatalf("status %s attempts %d, want in-progress 2", tk.Status, tk.Attempts)
	}
	if tk.PR != "" {
		t.Fatalf("pr %q kept: the next review must push and adopt it again", tk.PR)
	}
	sent := p.core.Sent(p.worker)
	if len(sent) != 1 {
		t.Fatalf("worker sent %d messages", len(sent))
	}
	msg := sent[0]
	for _, want := range []string{
		"rotor: revision attempt 2/3.",
		"test",
		"build\tstep\tline one\nbuild\tstep\tFAIL: TestThing (0.01s)",
		"rotor job submit",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "lint") {
		t.Errorf("message names the passing check:\n%s", msg)
	}
	if ev := lastEvent(t, p.cfg.Root); ev.From != "merging" || ev.To != "in-progress" || !strings.Contains(ev.Detail, "attempt 2/3") {
		t.Fatalf("event %+v", ev)
	}
	if fb, _ := ticket.PendingFeedback(p.cfg.Root, id1); fb != "" {
		t.Fatalf("feedback saved for a live worker: %q", fb)
	}
}

func TestChecksBounceWorkerGone(t *testing.T) {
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
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	if s := status(t, p.cfg.Root).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
	fb, err := ticket.PendingFeedback(p.cfg.Root, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fb, "rotor: revision attempt 1/3.") || !strings.Contains(fb, "FAIL: TestThing") {
		t.Fatalf("saved feedback %q", fb)
	}
	if ev := lastEvent(t, p.cfg.Root); !strings.Contains(ev.Detail, "feedback saved") {
		t.Fatalf("event %+v", ev)
	}
}

func TestChecksAttemptsExhausted(t *testing.T) {
	p := newChecksProject(t, 3)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	tk := status(t, p.cfg.Root)
	if tk.Status != ticket.Failed {
		t.Fatalf("status %s, want failed", tk.Status)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Fatalf("worker sent %q", got)
	}
	if ev := lastEvent(t, p.cfg.Root); !strings.Contains(ev.Detail, "max_attempts 3") || !strings.Contains(ev.Detail, "test") {
		t.Fatalf("event %+v", ev)
	}
}

func TestChecksNewHeadGetsItsOwnRerun(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	p.gh.mu.Lock()
	p.gh.replies[viewCmd] = ghReply{out: `{"state": "OPEN", "headRefOid": "fff9999"}`}
	p.gh.mu.Unlock()
	p.checks(list(check("test", "fail", laterFail)))
	if d := p.watch(t); !strings.Contains(d, "rerunning") {
		t.Fatalf("detail %q, want a rerun for the new head", d)
	}
	if p.count("run rerun") != 2 {
		t.Fatalf("reruns %d, want 2", p.count("run rerun"))
	}
}

func TestChecksNoneReported(t *testing.T) {
	p := newChecksProject(t, 0)
	p.gh.replies[checksCmd] = ghReply{err: fmt.Errorf("gh pr checks: no required checks reported on the '%s' branch", branch)}
	if d := p.watch(t); d != "" {
		t.Fatalf("detail %q", d)
	}
}

// A resubmission at the same head gets no second rerun, but its bounce is sent again.
func TestChecksBounceEachRound(t *testing.T) {
	p := newChecksProject(t, 0)
	p.checks(list(check("test", "fail", firstFail)))
	p.watch(t)
	p.checks(list(check("test", "fail", laterFail)))
	p.watch(t)
	// The worker resubmits without changing the head; grading sends it back to merge.
	for _, step := range []struct {
		to    ticket.Status
		actor ticket.Actor
	}{{ticket.Grading, ticket.Worker}, {ticket.Merging, ticket.Rotor}} {
		if _, _, err := job.Transition(p.cfg.Root, job.Request{Serial: id1.Job, To: step.to, Actor: step.actor,
			Edit: func(f *job.Job) error {
				f.SetPR(prURL)
				return nil
			}}); err != nil {
			t.Fatal(err)
		}
	}
	p.watch(t)
	if p.count("run rerun") != 1 {
		t.Fatalf("reruns %d: one per head", p.count("run rerun"))
	}
	if got := p.core.Sent(p.worker); len(got) != 2 {
		t.Fatalf("worker sent %d messages, want 2", len(got))
	}
	if tk := status(t, p.cfg.Root); tk.Attempts != 2 || tk.Status != ticket.InProgress {
		t.Fatalf("status %s attempts %d", tk.Status, tk.Attempts)
	}
}
