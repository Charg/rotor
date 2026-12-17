package reconcile_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"context"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// resumeEnv is a project whose job 00001's worker the account hold interrupted: its session s1
// ended on the usage limit at the turn the hold recorded, and the hold lifted a minute ago. A
// second interrupted agent's terminal is gone.
type resumeEnv struct {
	root, claude string
	core         *hctest.Fake
	worker       hc.Terminal
	fx           *fakeEffects
	effects      reconcile.Effects
}

// replacer is fakeEffects whose Replace starts a new worker terminal and records it with a new
// session, as ReplaceJob does.
type replacer struct {
	*fakeEffects
	e   *resumeEnv
	t   *testing.T
	new []hc.Terminal
}

func (r *replacer) Replace(ctx context.Context, id ticket.ID, reason string) error {
	w, err := r.e.core.Run(ctx, hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001",
	}})
	if err != nil {
		return err
	}
	if err := r.e.core.SetStatus(w.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		return err
	}
	r.new = append(r.new, w)
	testutil.WriteFile(r.t, r.e.root, "state/workers/00001.json", `{"terminal": "`+w.Address+`", "session": "s2"}`)
	writeJob(r.t, r.e.root, 1, ticket.InProgress, "worker: "+w.Address)
	return r.fakeEffects.Replace(ctx, id, reason)
}

func newResumeEnv(t *testing.T) *resumeEnv {
	t.Helper()
	e := &resumeEnv{claude: t.TempDir(), root: t.TempDir(), core: hctest.New(), fx: &fakeEffects{}}
	t.Setenv("CLAUDE_CONFIG_DIR", e.claude)
	w, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	e.worker = w
	e.turn(t)
	writeJob(t, e.root, 1, ticket.InProgress, "worker: "+w.Address)
	testutil.WriteFile(t, e.root, "state/workers/00001.json", `{"terminal": "`+w.Address+`", "session": "s1"}`)
	e.transcript(t, "limit")
	term, err := e.core.Get(t.Context(), w.Address)
	if err != nil {
		t.Fatal(err)
	}
	refused := cost.Refused{Kind: cost.RefusalLimit, RateLimitType: "five_hour"}
	now := time.Now()
	s := limit.State{Kind: cost.RefusalLimit, RateLimitType: "five_hour", Seen: now.Add(-time.Hour), Lifts: now.Add(-time.Minute),
		Interrupted: []limit.Agent{
			{Terminal: w.Address, Role: hc.RoleWorker, Job: "00001", Session: "s1", Turn: term.Turn},
			{Terminal: "gone-1", Role: hc.RoleGrader, Job: "00003", Subject: "00003/01", Session: "s9", Turn: 4},
		}, Escalated: []string{"five_hour"}}
	writeJSON(t, e.root, limit.File, s)
	writeJSON(t, e.root, limit.TurnsFile, map[string]limit.Turn{w.Address: {Turn: term.Turn, Refused: &refused}})
	return e
}

func writeJSON(t *testing.T, root, rel string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, rel, string(b))
}

// turn makes the worker work and go idle again: a turn ends.
func (e *resumeEnv) turn(t *testing.T) {
	t.Helper()
	for _, st := range []string{hc.StatusWorking, hc.StatusIdle} {
		if err := e.core.SetStatus(e.worker.Address, &hc.Status{State: st}); err != nil {
			t.Fatal(err)
		}
	}
}

// transcript makes session s1 end on the refusal fixture of kind.
func (e *resumeEnv) transcript(t *testing.T, kind string) { e.session(t, "s1", kind) }

// session makes session end on the refusal fixture of kind.
func (e *resumeEnv) session(t *testing.T, session, kind string) {
	t.Helper()
	fixture, err := os.ReadFile("../cost/testdata/refusal-" + kind + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, e.claude, "projects/-wt-00001/"+session+".jsonl", string(fixture))
}

// endTurn makes the terminal at addr work and go idle again.
func (e *resumeEnv) endTurn(t *testing.T, addr string) {
	t.Helper()
	for _, st := range []string{hc.StatusWorking, hc.StatusIdle} {
		if err := e.core.SetStatus(addr, &hc.Status{State: st}); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *resumeEnv) pass(t *testing.T) reconcile.Pass {
	t.Helper()
	fx := e.effects
	if fx == nil {
		fx = e.fx
	}
	r := &reconcile.Reconciler{Config: newConfig(e.root, 3), Core: e.core, Effects: fx, Git: worktrees{e.root}}
	p := r.Pass(t.Context())
	for _, o := range p.Done {
		if o.Err != nil {
			t.Errorf("%s: %v", o.Kind, o.Err)
		}
	}
	return p
}

func (e *resumeEnv) details(t *testing.T) []string {
	t.Helper()
	evs, err := events.Read(e.root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Detail)
	}
	return out
}

// Once the hold's lift time has passed, the live interrupted agent gets one resume note, the gone
// one is skipped, the hold is lowered and logged, and the next pass sends nothing.
func TestPassResumesInterruptedAgents(t *testing.T) {
	e := newResumeEnv(t)
	e.pass(t)
	sent := e.core.Sent(e.worker.Address)
	if len(sent) != 1 || !strings.Contains(sent[0], "usage limit (five_hour) that stopped your last turn has passed") {
		t.Fatalf("sent = %q", sent)
	}
	s, err := limit.Read(e.root)
	if err != nil || s.Up() || len(s.Interrupted) != 0 || len(s.Resumed) != 1 || s.Resumed[0].Terminal != e.worker.Address {
		t.Fatalf("hold = %+v, %v", s, err)
	}
	if !slices.ContainsFunc(e.details(t), func(d string) bool {
		return strings.HasPrefix(d, limit.LoweredPrefix) && strings.Contains(d, "told 1 interrupted agent to carry on, 1 gone")
	}) {
		t.Errorf("no lowered event: %q", e.details(t))
	}
	e.pass(t)
	if sent := e.core.Sent(e.worker.Address); len(sent) != 1 {
		t.Errorf("second pass sent again: %q", sent)
	}
	if got := e.fx.Calls(); len(got) != 0 {
		t.Errorf("calls = %q", got)
	}
}

// A resume note marked as sending before a restart isn't sent again.
func TestPassResumeMarkedSendingNotResent(t *testing.T) {
	e := newResumeEnv(t)
	s, _ := limit.Read(e.root)
	s.Interrupted[0].Sending = true
	writeJSON(t, e.root, limit.File, s)
	e.pass(t)
	if sent := e.core.Sent(e.worker.Address); len(sent) != 0 {
		t.Errorf("sent = %q, want nothing", sent)
	}
	if s, _ := limit.Read(e.root); s.Up() || len(s.Resumed) != 1 {
		t.Errorf("hold = %+v", s)
	}
}

// A resumed agent whose next turn ends on the usage limit again raises a new hold.
func TestResumedTurnRefusedRaisesHoldAgain(t *testing.T) {
	e := newResumeEnv(t)
	e.pass(t)
	e.transcript(t, "weekly")
	e.turn(t)
	e.pass(t)
	s, err := limit.Read(e.root)
	if err != nil || !s.Holds(time.Now()) || len(s.Interrupted) != 1 || s.Interrupted[0].Terminal != e.worker.Address || len(s.Resumed) != 0 {
		t.Fatalf("hold = %+v, %v", s, err)
	}
	if len(e.core.Sent(e.worker.Address)) != 1 {
		t.Errorf("sent = %q", e.core.Sent(e.worker.Address))
	}
}

// A resumed worker whose session can't carry on (poisoned) is replaced once, uncounted, and the
// replacement is watched in its place; when the replacement breaks too, mgmt is told and nothing
// is replaced again.
func TestResumedWorkerPoisonedReplacedOnceThenEscalates(t *testing.T) {
	e := newResumeEnv(t)
	rp := &replacer{fakeEffects: e.fx, e: e, t: t}
	e.effects = rp
	e.pass(t)
	e.transcript(t, "poisoned")
	e.turn(t)
	e.pass(t)
	if got := e.fx.Calls(); !slices.Equal(got, []string{"replace 00001"}) || len(rp.new) != 1 {
		t.Fatalf("calls = %q, want one replace", got)
	}
	next := rp.new[0]
	s, _ := limit.Read(e.root)
	if len(s.Resumed) != 1 || !s.Resumed[0].Replaced || s.Resumed[0].Watch != "" ||
		s.Resumed[0].Terminal != next.Address || s.Resumed[0].Session != "s2" {
		t.Fatalf("resumed = %+v, want the new worker %s with session s2", s.Resumed, next.Address)
	}
	evs, _ := events.Read(e.root)
	if n := reconcile.Redispatches(evs)[ticket.JobID(1)]; n != 0 {
		t.Errorf("%d redispatches", n)
	}
	e.pass(t)
	if got := e.fx.Calls(); len(got) != 1 {
		t.Fatalf("calls = %q, want still one", got)
	}

	// The replacement breaks too.
	e.session(t, "s2", "poisoned")
	e.endTurn(t, next.Address)
	e.pass(t)
	e.pass(t)
	if got := e.fx.Calls(); len(got) != 1 {
		t.Errorf("calls = %q, want no second replace", got)
	}
	if s, _ := limit.Read(e.root); len(s.Resumed) != 1 || s.Resumed[0].Watch != limit.WatchGaveUp {
		t.Errorf("resumed = %+v", s.Resumed)
	}
	evs, _ = events.Read(e.root)
	store, err := job.Load(e.root)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, esc := range escalate.Detect(store, evs) {
		if esc.Event == escalate.Limited {
			lines = append(lines, esc.Line())
		}
	}
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "rotor: limited poisoned 00001 - worker "+next.Address) {
		t.Errorf("limited escalations = %q", lines)
	}
}

// An interrupted agent a person already set working again gets no note: it is watched from its
// current turn, and the hold is lowered.
func TestPassResumeWorkingAgentNotSent(t *testing.T) {
	e := newResumeEnv(t)
	if err := e.core.SetStatus(e.worker.Address, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	term, _ := e.core.Get(t.Context(), e.worker.Address)
	e.pass(t)
	if sent := e.core.Sent(e.worker.Address); len(sent) != 0 {
		t.Errorf("sent = %q, want nothing", sent)
	}
	s, _ := limit.Read(e.root)
	if s.Up() || len(s.Resumed) != 1 || s.Resumed[0].Turn != term.Turn {
		t.Errorf("hold = %+v, want lowered with the worker resumed at turn %d", s, term.Turn)
	}
}

// A busy agent's note is unmarked and tried again next pass; the hold stays up until it goes out.
func TestPassResumeBusyRetries(t *testing.T) {
	e := newResumeEnv(t)
	e.core.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindStatusMismatch, "working, not idle"))
	r := &reconcile.Reconciler{Config: newConfig(e.root, 3), Core: e.core, Effects: e.fx, Git: worktrees{e.root}}
	p := r.Pass(t.Context())
	if !slices.ContainsFunc(p.Done, func(o reconcile.Outcome) bool { return o.Kind == reconcile.ResumeAgents && o.Err != nil }) {
		t.Errorf("outcomes = %+v, want a resume-agents error", p.Done)
	}
	s, _ := limit.Read(e.root)
	if !s.Up() || len(s.Interrupted) != 1 || s.Interrupted[0].Sending {
		t.Fatalf("hold = %+v, want it up with the worker unmarked", s)
	}
	e.core.Fail("terminal.send", nil)
	e.pass(t)
	if sent := e.core.Sent(e.worker.Address); len(sent) != 1 {
		t.Errorf("sent = %q, want the note", sent)
	}
	if s, _ := limit.Read(e.root); s.Up() || len(s.Interrupted) != 0 {
		t.Errorf("hold = %+v", s)
	}
}
