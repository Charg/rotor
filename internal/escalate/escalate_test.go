package escalate_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/concern"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

var t0 = time.Date(2026, 3, 4, 10, 0, 0, 123456789, time.UTC)

func writeTicket(t *testing.T, root, job string, n int, status ticket.Status) {
	t.Helper()
	testutil.WriteFile(t, root, fmt.Sprintf("jobs/%s/issues/%02d-t%d.md", job, n, n),
		fmt.Sprintf("---\ntitle: T%d\nstatus: %s\n---\n\n# T%d\n", n, status, n))
}

// writeSpec writes the spec of job (a directory such as feat-00001) with status.
func writeSpec(t *testing.T, root, job string, status ticket.Status) {
	t.Helper()
	testutil.WriteFile(t, root, "jobs/"+job+"/spec.md", fmt.Sprintf("---\nstatus: %s\n---\n\n# %s\n", status, job))
}

func logTransition(t *testing.T, root, id string, from, to ticket.Status, at time.Time) {
	t.Helper()
	if err := events.Append(root, events.Event{TS: at, Ticket: id, From: string(from), To: string(to), Actor: "rotor"}); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, root string) (*job.Store, []events.Event) {
	t.Helper()
	s, err := job.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	return s, evs
}

func names(es []escalate.Escalation) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.String())
	}
	return out
}

func TestDetect(t *testing.T) {
	root := t.TempDir()
	// feat-00001: failed, though its tickets are done; feat-00002: all done; feat-00003: all done
	// but a broken file; feat-00004: in progress.
	writeSpec(t, root, "feat-00001", ticket.Failed)
	writeTicket(t, root, "feat-00001", 1, ticket.Done)
	writeTicket(t, root, "feat-00001", 2, ticket.Done)
	writeTicket(t, root, "docs-00002", 1, ticket.Done)
	writeTicket(t, root, "docs-00002", 2, ticket.Done)
	writeTicket(t, root, "misc-00003", 1, ticket.Done)
	testutil.WriteFile(t, root, "jobs/misc-00003/issues/02-broken.md", "no frontmatter")
	writeSpec(t, root, "more-00004", ticket.InProgress)
	writeTicket(t, root, "more-00004", 1, ticket.Ready)
	logTransition(t, root, "00001", ticket.InProgress, ticket.Failed, t0)
	logTransition(t, root, "00001", ticket.Failed, ticket.Ready, t0.Add(time.Minute))
	logTransition(t, root, "00001", ticket.InProgress, ticket.Failed, t0.Add(2*time.Minute))
	logTransition(t, root, "00002/01", ticket.Ready, ticket.Done, t0.Add(time.Minute))
	logTransition(t, root, "00002/02", ticket.Ready, ticket.Done, t0.Add(3*time.Minute))

	got := escalate.Detect(load(t, root))
	if want := []string{"failed 00001", "job-done docs-00002"}; !slices.Equal(names(got), want) {
		t.Fatalf("detected %v, want %v", names(got), want)
	}
	// Keyed by the last failure and the last done, so a re-failure after a retry is a new one.
	if !strings.Contains(got[0].Key, t0.Add(2*time.Minute).Format(time.RFC3339Nano)) {
		t.Errorf("failed key %q isn't the last failure", got[0].Key)
	}
	if !strings.Contains(got[1].Key, t0.Add(3*time.Minute).Format(time.RFC3339Nano)) {
		t.Errorf("feature key %q isn't the last done", got[1].Key)
	}
	if l := got[0].Line(); l != "rotor: failed 00001 - see rotor job show 00001" {
		t.Errorf("line %q", l)
	}
	if l := got[1].Line(); !strings.HasPrefix(l, "rotor: job-done docs-00002 - see ") || strings.Contains(l, "\n") {
		t.Errorf("line %q", l)
	}
}

type env struct {
	root  string
	core  *hctest.Fake
	relay *escalate.Relay
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	core := hctest.New()
	return &env{root: root, core: core, relay: &escalate.Relay{Data: root, Project: "proj", Core: core}}
}

// mgmt starts a mgmt terminal for the project in the given status.
func (e *env) mgmt(t *testing.T, state string) string {
	t.Helper()
	term, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RoleMgmt}})
	if err != nil {
		t.Fatal(err)
	}
	e.status(t, term.Address, state)
	return term.Address
}

func (e *env) status(t *testing.T, addr, state string) {
	t.Helper()
	if err := e.core.SetStatus(addr, &hc.Status{State: state}); err != nil {
		t.Fatal(err)
	}
}

// fail fails job feat-0000<n> at time at.
func (e *env) fail(t *testing.T, n int, at time.Time) {
	t.Helper()
	dir := fmt.Sprintf("feat-%05d", n)
	writeSpec(t, e.root, dir, ticket.Failed)
	writeTicket(t, e.root, dir, 1, ticket.Ready)
	logTransition(t, e.root, job.FormatSerial(n), ticket.InProgress, ticket.Failed, at)
}

func (e *env) run(t *testing.T) []escalate.Result {
	t.Helper()
	res := e.relay.Run(context.Background())
	for _, r := range res {
		if r.Err != nil {
			t.Errorf("%s: %v", r.Escalation, r.Err)
		}
	}
	return res
}

func (e *env) pending(t *testing.T) []string {
	t.Helper()
	p, err := escalate.ReadPending(e.root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range p {
		out = append(out, x.String())
	}
	return out
}

func TestDeliverWhenIdle(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	e.fail(t, 1, t0)

	res := e.run(t)
	if len(res) != 1 || res[0].State != escalate.Delivered {
		t.Fatalf("results %+v", res)
	}
	if got := e.core.Sent(addr); !slices.Equal(got, []string{"rotor: failed 00001 - see rotor job show 00001"}) {
		t.Errorf("sent %q", got)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("still pending %v", p)
	}
	// Logged on the job.
	_, evs := load(t, e.root)
	if last := evs[len(evs)-1]; last.Ticket != "00001" || !strings.Contains(last.Detail, "delivered") {
		t.Errorf("last event %+v", last)
	}
	// Never through a raw condition the core rejects.
	for _, c := range e.core.CallsTo("terminal.send") {
		if p := c.(hc.SendParams); p.If != "" && p.If != hc.StatusIdle {
			t.Errorf("send with if %q", p.If)
		}
	}
}

func TestDeliverWhenWorkingGoesIdle(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	e.fail(t, 1, t0)

	if res := e.run(t); len(res) != 0 {
		t.Errorf("results while working %+v", res)
	}
	if got := e.core.Sent(addr); len(got) != 0 {
		t.Fatalf("typed into a working mgmt: %q", got)
	}
	if p := e.pending(t); !slices.Equal(p, []string{"failed 00001"}) {
		t.Fatalf("pending %v", p)
	}

	e.status(t, addr, hc.StatusIdle)
	if res := e.run(t); len(res) != 1 || res[0].State != escalate.Delivered {
		t.Fatalf("results after idle %+v", res)
	}
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Errorf("sent %q", got)
	}
}

func TestDeliverWhenDone(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusDone)
	e.fail(t, 1, t0)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Errorf("sent %q", got)
	}
}

func TestQueueWhileMgmtMissing(t *testing.T) {
	e := newEnv(t)
	e.fail(t, 1, t0)
	// A mgmt of another project, the project's planner and an exited mgmt don't count.
	other, _ := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "other", hc.LabelRole: hc.RoleMgmt}})
	e.status(t, other.Address, hc.StatusIdle)
	planner, _ := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RolePlanner}})
	e.status(t, planner.Address, hc.StatusIdle)
	dead := e.mgmt(t, hc.StatusIdle)
	if err := e.core.Finish(dead, 0); err != nil {
		t.Fatal(err)
	}

	if res := e.run(t); len(res) != 0 {
		t.Errorf("results with no mgmt %+v", res)
	}
	if p := e.pending(t); !slices.Equal(p, []string{"failed 00001"}) {
		t.Fatalf("pending %v", p)
	}
	if len(e.core.CallsTo("terminal.send")) != 0 {
		t.Errorf("sent with no mgmt")
	}

	addr := e.mgmt(t, hc.StatusIdle)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Errorf("sent %q", got)
	}
	if got := e.core.Sent(planner.Address); len(got) != 0 {
		t.Errorf("sent to the planner %q", got)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("still pending %v", p)
	}
}

func TestQueueWhenMgmtGoneMidSend(t *testing.T) {
	e := newEnv(t)
	e.mgmt(t, hc.StatusIdle)
	e.core.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindNotFound, "gone"))
	e.fail(t, 1, t0)
	e.run(t)
	if p := e.pending(t); !slices.Equal(p, []string{"failed 00001"}) {
		t.Errorf("pending %v", p)
	}
}

func TestExactlyOnceAcrossRestarts(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	e.fail(t, 1, t0)
	e.run(t)

	// A new board: a fresh Relay on the same files, many passes.
	for range 3 {
		restarted := &escalate.Relay{Data: e.root, Project: "proj", Core: e.core}
		if res := restarted.Run(t.Context()); len(res) != 0 {
			t.Errorf("results after restart %+v", res)
		}
	}
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Fatalf("sent %d times: %q", len(got), got)
	}

	// Retried and failed again: a new failure, escalated once more.
	logTransition(t, e.root, "00001", ticket.Failed, ticket.Ready, t0.Add(time.Minute))
	e.fail(t, 1, t0.Add(2*time.Minute))
	e.run(t)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 2 {
		t.Errorf("sent %q", got)
	}
}

func TestQueuedSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	e.fail(t, 1, t0)
	e.run(t)

	e.status(t, addr, hc.StatusIdle)
	restarted := &escalate.Relay{Data: e.root, Project: "proj", Core: e.core}
	restarted.Run(t.Context())
	restarted.Run(t.Context())
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Errorf("sent %q", got)
	}
	recs, err := escalate.Read(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].State != escalate.Queued || recs[1].State != escalate.Delivered {
		t.Errorf("records %+v", recs)
	}
}

func TestOnePerRoundOldestFirst(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	e.fail(t, 2, t0.Add(time.Minute))
	e.fail(t, 1, t0)

	e.run(t)
	if got := e.core.Sent(addr); len(got) != 1 || !strings.Contains(got[0], "failed 00001 ") {
		t.Fatalf("first round sent %q", got)
	}
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 2 || !strings.Contains(got[1], "failed 00002 ") {
		t.Errorf("second round sent %q", got)
	}
}

func TestDropWhenNoLongerApplies(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	e.fail(t, 1, t0)
	e.run(t)

	// The human retried it before mgmt was free.
	writeSpec(t, e.root, "feat-00001", ticket.Ready)
	logTransition(t, e.root, "00001", ticket.Failed, ticket.Ready, t0.Add(time.Minute))
	e.status(t, addr, hc.StatusIdle)
	res := e.run(t)
	if len(res) != 1 || res[0].State != escalate.Dropped {
		t.Fatalf("results %+v", res)
	}
	if got := e.core.Sent(addr); len(got) != 0 {
		t.Errorf("sent %q", got)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("still pending %v", p)
	}
}

func TestJobDone(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	writeSpec(t, e.root, "feat-00001", ticket.InProgress)
	writeTicket(t, e.root, "feat-00001", 1, ticket.Done)
	writeTicket(t, e.root, "feat-00001", 2, ticket.Ready)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 0 {
		t.Fatalf("sent before the feature is done: %q", got)
	}

	// Every ticket done isn't the job done: it still has grading and review ahead.
	writeTicket(t, e.root, "feat-00001", 2, ticket.Done)
	logTransition(t, e.root, "00001/02", ticket.Ready, ticket.Done, t0)
	for _, s := range []ticket.Status{ticket.InProgress, ticket.Grading, ticket.Merging} {
		writeSpec(t, e.root, "feat-00001", s)
		e.run(t)
		if got := e.core.Sent(addr); len(got) != 0 {
			t.Fatalf("sent while the feature is %s: %q", s, got)
		}
	}

	writeSpec(t, e.root, "feat-00001", ticket.Done)
	logTransition(t, e.root, "00001", ticket.Merging, ticket.Done, t0.Add(time.Hour))
	e.run(t)
	e.run(t)
	got := e.core.Sent(addr)
	if len(got) != 1 || !strings.HasPrefix(got[0], "rotor: job-done feat-00001 - see ") {
		t.Fatalf("sent %q", got)
	}
	s, evs := load(t, e.root)
	d := escalate.Detect(s, evs)
	if len(d) != 1 || !strings.HasSuffix(d[0].Key, " "+t0.Add(time.Hour).Format(time.RFC3339Nano)) {
		t.Errorf("detected %+v, want keyed by the feature's own done", d)
	}

	// Reopened and done again: a second, distinct escalation.
	e.status(t, addr, hc.StatusIdle)
	writeSpec(t, e.root, "feat-00001", ticket.Ready)
	logTransition(t, e.root, "00001", ticket.Done, ticket.Ready, t0.Add(2*time.Hour))
	e.run(t)
	writeSpec(t, e.root, "feat-00001", ticket.Done)
	logTransition(t, e.root, "00001", ticket.Merging, ticket.Done, t0.Add(3*time.Hour))
	e.run(t)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 2 || got[1] != got[0] {
		t.Errorf("sent %q, want the escalation twice", got)
	}
	if s, evs := load(t, e.root); escalate.Detect(s, evs)[0].Key == d[0].Key {
		t.Errorf("done again kept key %q", d[0].Key)
	}
}

// A done spike's job-done line names the kind and its report; a feature's is unchanged.
func TestJobDoneLine(t *testing.T) {
	root := t.TempDir()
	writeSpec(t, root, "feat-00001", ticket.Done)
	testutil.WriteFile(t, root, "jobs/why-00002/spec.md",
		"---\nstatus: done\nkind: spike\n---\n\n# Why\n\n## Questions\n\n1. Why?\n")
	logTransition(t, root, "00001", ticket.Merging, ticket.Done, t0)
	logTransition(t, root, "00002", ticket.Grading, ticket.Done, t0.Add(time.Hour))
	s, evs := load(t, root)
	var lines []string
	for _, e := range escalate.Detect(s, evs) {
		lines = append(lines, e.Line())
	}
	want := []string{
		"rotor: job-done feat-00001 - see rotor ticket ls, " + root + "/jobs/feat-00001/ and " + root + "/state/results/",
		"rotor: job-done why-00002 (spike) - see " + root + "/jobs/why-00002/report.md",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
}

// A done spike with a conclusion names its proposal count and conclusion; one done before
// proposals (no conclusion) keeps the line above.
func TestJobDoneLineProposals(t *testing.T) {
	spike := "---\nstatus: done\nkind: spike\n---\n\n# Why\n\n## Questions\n\n1. Why?\n"
	for _, tc := range []struct {
		name, report string
		proposals    []string
		want         string
	}{
		{"two proposals", "# Report\n\n## Conclusion\n\nYes, in two\n  steps.\n\n## Notes\n", []string{"P1-a.md", "P2-b.md"},
			"rotor: job-done why-00002 (spike, 2 proposals) - Yes, in two steps. - see "},
		{"one proposal", "## Conclusion\n\nOnce.\n", []string{"P1-a.md"},
			"rotor: job-done why-00002 (spike, 1 proposal) - Once. - see "},
		{"none", "## Conclusion\n\nNothing follows: it already works.\n", nil,
			"rotor: job-done why-00002 (spike, no proposals) - Nothing follows: it already works. - see "},
		{"old spike", "# Report\n\n## Answers\n\nYes.\n", []string{"P1-a.md"},
			"rotor: job-done why-00002 (spike) - see "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			testutil.WriteFile(t, root, "jobs/why-00002/spec.md", spike)
			testutil.WriteFile(t, root, "jobs/why-00002/report.md", tc.report)
			for _, p := range tc.proposals {
				testutil.WriteFile(t, root, "jobs/why-00002/proposals/"+p, "---\ntitle: X\nstatus: open\n---\n")
			}
			logTransition(t, root, "00002", ticket.Grading, ticket.Done, t0)
			s, evs := load(t, root)
			d := escalate.Detect(s, evs)
			if len(d) != 1 {
				t.Fatalf("detected %+v", d)
			}
			if want := tc.want + root + "/jobs/why-00002/report.md"; d[0].Line() != want {
				t.Errorf("line = %q, want %q", d[0].Line(), want)
			}
		})
	}
}

// A job with no frontmatter is done exactly when its tickets are, so it is still keyed by the
// last of them.
func TestJobDoneDerived(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	writeTicket(t, e.root, "feat-00001", 1, ticket.Done)
	writeTicket(t, e.root, "feat-00001", 2, ticket.Done)
	logTransition(t, e.root, "00001/02", ticket.Ready, ticket.Done, t0)
	e.run(t)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 1 || !strings.HasPrefix(got[0], "rotor: job-done feat-00001 - see ") {
		t.Errorf("sent %q", got)
	}
	s, evs := load(t, e.root)
	if d := escalate.Detect(s, evs); len(d) != 1 || !strings.HasSuffix(d[0].Key, " "+t0.Format(time.RFC3339Nano)) {
		t.Errorf("detected %+v, want keyed by the last ticket done", d)
	}

	// A new ticket, done later: a second escalation. Only jobs with frontmatter changed key
	// under the job-done rule, so only they skip one already delivered under another key.
	e.status(t, addr, hc.StatusIdle)
	writeTicket(t, e.root, "feat-00001", 3, ticket.Ready)
	e.run(t)
	writeTicket(t, e.root, "feat-00001", 3, ticket.Done)
	logTransition(t, e.root, "00001/03", ticket.Ready, ticket.Done, t0.Add(time.Hour))
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 2 || got[1] != got[0] {
		t.Errorf("sent %q, want the escalation again after ticket 3", got)
	}
}

// A job that escalated under the old rule (when its tickets were all done) isn't escalated again
// when it reaches done and its key changes; once reopened and done again, it is.
func TestJobDoneAlreadyEscalatedUnderOldRule(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusIdle)
	writeSpec(t, e.root, "feat-00001", ticket.Merging)
	writeTicket(t, e.root, "feat-00001", 1, ticket.Done)
	logTransition(t, e.root, "00001/01", ticket.Ready, ticket.Done, t0)
	old := escalate.Escalation{Key: "job-done feat-00001 " + t0.Format(time.RFC3339Nano), Event: escalate.JobDone, Subject: "feat-00001"}
	for _, st := range []escalate.State{escalate.Queued, escalate.Delivered} {
		if err := escalate.Append(e.root, escalate.Record{TS: t0.Add(time.Minute), Escalation: old, State: st}); err != nil {
			t.Fatal(err)
		}
	}

	writeSpec(t, e.root, "feat-00001", ticket.Done)
	logTransition(t, e.root, "00001", ticket.Merging, ticket.Done, t0.Add(time.Hour))
	e.run(t)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 0 {
		t.Fatalf("escalated again under the new key: %q", got)
	}

	writeSpec(t, e.root, "feat-00001", ticket.Ready)
	logTransition(t, e.root, "00001", ticket.Done, ticket.Ready, t0.Add(2*time.Hour))
	e.run(t)
	writeSpec(t, e.root, "feat-00001", ticket.Done)
	logTransition(t, e.root, "00001", ticket.Merging, ticket.Done, t0.Add(3*time.Hour))
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Errorf("sent %q after done again, want one", got)
	}
}

// An old-rule escalation still pending when the job reaches done is replaced, not lost.
func TestJobDoneOldRulePendingReplaced(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	writeSpec(t, e.root, "feat-00001", ticket.Done)
	writeTicket(t, e.root, "feat-00001", 1, ticket.Done)
	logTransition(t, e.root, "00001/01", ticket.Ready, ticket.Done, t0)
	logTransition(t, e.root, "00001", ticket.Merging, ticket.Done, t0.Add(time.Hour))
	old := escalate.Escalation{Key: "job-done feat-00001 " + t0.Format(time.RFC3339Nano), Event: escalate.JobDone, Subject: "feat-00001"}
	if err := escalate.Append(e.root, escalate.Record{TS: t0.Add(time.Minute), Escalation: old, State: escalate.Queued}); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	e.status(t, addr, hc.StatusIdle)
	e.run(t)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 1 {
		t.Errorf("sent %q, want one", got)
	}
}

func TestConcernQueuedWhileBusyAndDeliveredOnce(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	c, err := concern.Raise(e.root, concern.Request{Title: "Flaky test", RaisedBy: "00002/01", Actor: ticket.Worker})
	if err != nil {
		t.Fatal(err)
	}
	if c.ID.String() != "00001/01" {
		t.Fatalf("concern %s", c.ID)
	}
	if res := e.run(t); len(res) != 0 {
		t.Errorf("results while working %+v", res)
	}
	if p := e.pending(t); !slices.Equal(p, []string{"concern 00001/01"}) {
		t.Fatalf("pending %v", p)
	}
	e.status(t, addr, hc.StatusIdle)
	if res := e.run(t); len(res) != 1 || res[0].State != escalate.Delivered {
		t.Fatalf("results after idle %+v", res)
	}
	want := []string{"rotor: concern 00001/01 - see rotor ticket show 00001/01"}
	if got := e.core.Sent(addr); !slices.Equal(got, want) {
		t.Errorf("sent %q", got)
	}
	// Restarting and running again sends nothing new.
	e.status(t, addr, hc.StatusIdle)
	e.relay = &escalate.Relay{Data: e.root, Project: "proj", Core: e.core}
	e.run(t)
	if _, err := concern.Resolve(e.root, ticket.Human, 1, "went to 00009"); err != nil {
		t.Fatal(err)
	}
	// With every concern resolved the inbox is all done, but it is never "job-done".
	e.run(t)
	if got := e.core.Sent(addr); !slices.Equal(got, want) {
		t.Errorf("sent %q, want only %q", got, want)
	}
	if p := e.pending(t); len(p) != 0 {
		t.Errorf("pending %v", p)
	}
}

func TestConcernResolvedBeforeDeliveryIsDropped(t *testing.T) {
	e := newEnv(t)
	addr := e.mgmt(t, hc.StatusWorking)
	if _, err := concern.Raise(e.root, concern.Request{Title: "Thing", Actor: ticket.Worker}); err != nil {
		t.Fatal(err)
	}
	e.run(t)
	if _, err := concern.Resolve(e.root, ticket.Human, 1, "dup of 00003/02"); err != nil {
		t.Fatal(err)
	}
	res := e.run(t)
	if len(res) != 1 || res[0].State != escalate.Dropped || res[0].Event != escalate.Concern {
		t.Fatalf("results %+v", res)
	}
	e.status(t, addr, hc.StatusIdle)
	e.run(t)
	if got := e.core.Sent(addr); len(got) != 0 {
		t.Errorf("sent %q", got)
	}
}

func logStall(t *testing.T, root, id string, at time.Time) {
	t.Helper()
	logStallAs(t, root, id, ticket.Merging, at)
}

// logStallAs logs a stall with the stage named status: merging, or review in a log written
// before the rename.
func logStallAs(t *testing.T, root, id string, status ticket.Status, at time.Time) {
	t.Helper()
	if err := events.Append(root, events.Event{TS: at, Ticket: id, From: string(status), To: string(status),
		Actor: "rotor", Detail: escalate.StallPrefix + "PR https://github.com/o/r/pull/7 unchanged"}); err != nil {
		t.Fatal(err)
	}
}

// A stall logged for a merging job escalates once per log entry, and only while that stay in
// review lasts.
func TestDetectStalled(t *testing.T) {
	root := t.TempDir()
	writeSpec(t, root, "feat-00001", ticket.Merging)
	writeTicket(t, root, "feat-00001", 1, ticket.Ready)
	logTransition(t, root, "00001", ticket.Grading, ticket.Merging, t0)
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v before a stall", names(got))
	}
	logStall(t, root, "00001", t0.Add(time.Hour))
	got := escalate.Detect(load(t, root))
	if !slices.Equal(names(got), []string{"stalled 00001"}) {
		t.Fatalf("detected %v", names(got))
	}
	if l := got[0].Line(); l != "rotor: stalled 00001 - see rotor job show 00001" {
		t.Errorf("line %q", l)
	}
	first := got[0].Key

	// Bounced and back in merging: the old stall is history.
	logTransition(t, root, "00001", ticket.Merging, ticket.InProgress, t0.Add(2*time.Hour))
	logTransition(t, root, "00001", ticket.Grading, ticket.Merging, t0.Add(3*time.Hour))
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v after a new stay in merging", names(got))
	}
	logStall(t, root, "00001", t0.Add(4*time.Hour))
	if got := escalate.Detect(load(t, root)); len(got) != 1 || got[0].Key == first {
		t.Fatalf("detected %+v, want a new stalled key", got)
	}
	writeSpec(t, root, "feat-00001", ticket.InProgress)
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v for a feature out of review", names(got))
	}
}

// Checks that keep being cancelled escalate once per log entry, only while that stay in merging
// lasts, and a stall logged after doesn't hide them.
func TestDetectCancelled(t *testing.T) {
	root := t.TempDir()
	writeSpec(t, root, "feat-00001", ticket.Merging)
	writeTicket(t, root, "feat-00001", 1, ticket.Ready)
	logTransition(t, root, "00001", ticket.Grading, ticket.Merging, t0)
	logCancelled := func(at time.Time) {
		t.Helper()
		if err := events.Append(root, events.Event{TS: at, Ticket: "00001", From: "merging", To: "merging", Actor: "rotor",
			Detail: escalate.CancelledDetail("https://github.com/o/r/pull/7", "abc1234def", "test (ci), lint (ci)",
				"cancelled again after 3 reruns")}); err != nil {
			t.Fatal(err)
		}
	}
	logCancelled(t0.Add(time.Hour))
	logStall(t, root, "00001", t0.Add(2*time.Hour))
	got := escalate.Detect(load(t, root))
	if !slices.Equal(names(got), []string{"cancelled 00001", "stalled 00001"}) {
		t.Fatalf("detected %v", names(got))
	}
	want := "rotor: cancelled 00001 - required checks keep being cancelled on abc1234: test (ci), lint (ci) - see rotor job show 00001"
	if l := got[0].Line(); l != want {
		t.Errorf("line %q, want %q", l, want)
	}
	logTransition(t, root, "00001", ticket.Merging, ticket.InProgress, t0.Add(3*time.Hour))
	logTransition(t, root, "00001", ticket.Grading, ticket.Merging, t0.Add(4*time.Hour))
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v after a new stay in merging", names(got))
	}
	logCancelled(t0.Add(5 * time.Hour))
	writeSpec(t, root, "feat-00001", ticket.InProgress)
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v for a job out of merging", names(got))
	}
}

// A stay in review, the code review stage, is not a stay in merging: it never stalls, and a later
// move into merging starts a fresh stay.
func TestDetectStalledNotInReview(t *testing.T) {
	root := t.TempDir()
	writeSpec(t, root, "feat-00001", ticket.Merging)
	writeTicket(t, root, "feat-00001", 1, ticket.Ready)
	logTransition(t, root, "00001", ticket.Grading, ticket.Merging, t0)
	logStallAs(t, root, "00001", ticket.Merging, t0.Add(time.Hour))
	if got := escalate.Detect(load(t, root)); !slices.Equal(names(got), []string{"stalled 00001"}) {
		t.Fatalf("detected %v", names(got))
	}
	logTransition(t, root, "00001", ticket.Merging, ticket.InProgress, t0.Add(2*time.Hour))
	logTransition(t, root, "00001", ticket.Grading, ticket.Review, t0.Add(3*time.Hour))
	logTransition(t, root, "00001", ticket.Review, ticket.Merging, t0.Add(4*time.Hour))
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v after a new stay in merging", names(got))
	}
}

// A worker's question escalates once per ask, and stops once the job is answered.
func TestDetectNeedsInput(t *testing.T) {
	root := t.TempDir()
	writeSpec(t, root, "feat-00001", ticket.InProgress)
	writeTicket(t, root, "feat-00001", 1, ticket.Ready)
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v before a question", names(got))
	}
	if _, err := job.Ask(root, 1, 0, "Which way?"); err != nil {
		t.Fatal(err)
	}
	got := escalate.Detect(load(t, root))
	if !slices.Equal(names(got), []string{"needs-input 00001"}) {
		t.Fatalf("detected %v", names(got))
	}
	if l := got[0].Line(); l != "rotor: needs-input 00001 - see rotor job show 00001" {
		t.Errorf("line %q", l)
	}
	first := got[0].Key
	if again := escalate.Detect(load(t, root)); len(again) != 1 || again[0].Key != first {
		t.Fatalf("detected %+v on a second pass, want the same key", again)
	}

	// Answered: nothing more to tell.
	if _, _, err := job.Transition(root, job.Request{
		Serial: 1, From: ticket.NeedsInput, To: ticket.InProgress, Actor: ticket.Human, Detail: "this way",
		Edit: func(f *job.Job) error { _, err := job.RecordAnswer(f, "this way"); return err },
	}); err != nil {
		t.Fatal(err)
	}
	if got := escalate.Detect(load(t, root)); len(got) != 0 {
		t.Fatalf("detected %v after the answer", names(got))
	}

	// Asked again: a new key.
	time.Sleep(time.Millisecond)
	if _, err := job.Ask(root, 1, 0, "And now?"); err != nil {
		t.Fatal(err)
	}
	if got := escalate.Detect(load(t, root)); len(got) != 1 || got[0].Event != "needs-input" || got[0].Key == first {
		t.Fatalf("detected %+v, want a new needs-input key", got)
	}
}

// A job failed at code review says so and names the review report; one that failed at grading
// after an earlier review failure does not.
func TestDetectFailedAtReview(t *testing.T) {
	root := t.TempDir()
	writeSpec(t, root, "feat-00001", ticket.Failed)
	writeTicket(t, root, "feat-00001", 1, ticket.Done)
	logTransition(t, root, "00001", ticket.Review, ticket.Failed, t0)
	got := escalate.Detect(load(t, root))
	if !slices.Equal(names(got), []string{"failed 00001"}) {
		t.Fatalf("detected %v", names(got))
	}
	if l := got[0].Line(); l != "rotor: failed 00001 at review - see "+root+"/state/reports/00001.json and rotor job show 00001" {
		t.Errorf("line %q", l)
	}
	logTransition(t, root, "00001", ticket.Failed, ticket.Ready, t0.Add(time.Minute))
	logTransition(t, root, "00001", ticket.Grading, ticket.Failed, t0.Add(2*time.Minute))
	got = escalate.Detect(load(t, root))
	if len(got) != 1 || got[0].Line() != "rotor: failed 00001 - see rotor job show 00001" {
		t.Errorf("failed at grading: %+v", got)
	}
}
