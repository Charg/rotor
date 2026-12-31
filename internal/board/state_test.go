package board

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

var now = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)

const prURL = "https://github.com/o/r/pull/7"

// newState is a state with an empty project in it, its core up.
func newState() *State {
	return &State{Files: Files{Jobs: map[int]*job.Job{}}, Config: config.Default("/repo"), CoreUp: true, Now: now}
}

// add puts a job with the given frontmatter lines and body in the project.
func (s *State) add(t *testing.T, serial int, fm, body string, tickets ...*ticket.Ticket) *job.Job {
	t.Helper()
	dir := fmt.Sprintf("/repo/jobs/f-%05d", serial)
	f, err := job.Parse(serial, "f", dir, dir+"/spec.md", []byte(fmt.Sprintf("---\n%s\n---\n# Job %d\n%s", fm, serial, body)), tickets)
	if err != nil {
		t.Fatal(err)
	}
	s.Files.Jobs[serial] = f
	return f
}

func (s *State) moved(serial int, from, to, detail string) {
	s.Files.Events = append(s.Files.Events, events.Event{TS: now, Ticket: job.FormatSerial(serial), From: from, To: to, Detail: detail})
}

func (s *State) hold(age time.Duration, w reconcile.Wait) {
	at := now.Add(-age)
	s.Files.Decision = &reconcile.Record{At: at, Checked: at, Waiting: []reconcile.Wait{w}}
}

func (s *State) worker(serial int, addr string) {
	if s.Mirror.Terminals == nil {
		s.Mirror.Terminals = map[string]hc.Terminal{}
	}
	s.Mirror.Terminals[addr] = hc.Terminal{Address: addr, Labels: map[string]string{hc.LabelJob: job.FormatSerial(serial)}}
}

func question(t *testing.T) *ticket.Ticket {
	t.Helper()
	tt, err := ticket.Parse(ticket.ID{Job: 1, Number: 2}, "f", "two", "/repo/jobs/f-00001/issues/02-two.md",
		[]byte("---\ntitle: Two\nstatus: ready\n---\n## Question\n\nRed or blue?\n"))
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

func green(auto bool) merge.PRSnapshot {
	return merge.PRSnapshot{URL: prURL, State: merge.StateOpen, Mergeable: merge.MergeableMergeable, AutoMerge: auto, CheckedAt: now}
}

func waitingReview() merge.PRSnapshot {
	s := green(false)
	s.ReviewDecision = merge.ReviewReviewRequired
	return s
}

func (s *State) autoAccept(state, detail string) {
	s.Config.MergePolicy, s.Config.LocalPush, s.Config.LocalAccept = config.MergeLocal, true, config.AcceptAuto
	s.moved(1, "review", "merging", "")
	s.Files.Autos = map[int]merge.AutoLand{1: {Round: 1, State: state, Detail: detail}}
}

// Every case of Callout, and that a job is under Needs you exactly when it has one.
func TestCallout(t *testing.T) {
	leftover := reconcile.Wait{ID: ticket.JobID(1), Kind: reconcile.WaitLeftover, Reason: "old worker t1 live: reap it"}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, s *State) *job.Job
		want  string // "" for no callout
		on    ticket.ID
		acts  []Action
	}{
		{"question on the spec", func(t *testing.T, s *State) *job.Job {
			s.worker(1, "t1")
			return s.add(t, 1, "status: needs-input\npr: "+prURL, "\n## Question\n\nWhich one?\n")
		}, "Which one?", ticket.ID{}, []Action{ActionAnswer, ActionFocus, ActionOpenPR}},
		{"question on a ticket", func(t *testing.T, s *State) *job.Job {
			return s.add(t, 1, "status: needs-input", "", question(t))
		}, "Red or blue?", ticket.ID{Job: 1, Number: 2}, []Action{ActionAnswer}},
		{"failed at review", func(t *testing.T, s *State) *job.Job {
			s.moved(1, "grading", "review", "")
			s.moved(1, "review", "failed", "no more rounds")
			s.Files.Reviews = map[int]Review{1: {HasReport: true, ReportPath: "/r.md"}}
			return s.add(t, 1, "status: failed", "")
		}, "failed at review round 1: no more rounds", ticket.ID{}, []Action{ActionRetry, ActionWaive, ActionReport}},
		{"failed", func(t *testing.T, s *State) *job.Job {
			s.moved(1, "in-progress", "failed", "worker died")
			return s.add(t, 1, "status: failed", "")
		}, "failed: worker died", ticket.ID{}, []Action{ActionLog, ActionRetry}},
		{"failed for no recorded reason", func(t *testing.T, s *State) *job.Job {
			return s.add(t, 1, "status: failed", "")
		}, "failed", ticket.ID{}, []Action{ActionLog, ActionRetry}},
		{"leftover worker, by the record", func(t *testing.T, s *State) *job.Job {
			s.hold(0, leftover)
			return s.add(t, 1, "status: ready", "")
		}, "old worker t1 live: reap it", ticket.ID{}, []Action{ActionLog, ActionReap}},
		{"leftover worker, by the board's own pass", func(t *testing.T, s *State) *job.Job {
			s.Pass = &reconcile.Pass{At: now, Waiting: []reconcile.Wait{leftover}}
			return s.add(t, 1, "status: ready", "")
		}, "old worker t1 live: reap it", ticket.ID{}, []Action{ActionLog, ActionReap}},
		{"merges after a failed job", func(t *testing.T, s *State) *job.Job {
			s.add(t, 2, "status: failed", "")
			s.Files.PRs = map[int]merge.PRSnapshot{1: green(false)}
			return s.add(t, 1, "status: merging\nmerges_after: [\"00002\"]", "")
		}, "merges after 00002 Job 2, which failed: retry it, or drop it from this job's merges_after", ticket.ID{},
			[]Action{ActionLog, ActionOpenPR}},
		{"merges after a running job", func(t *testing.T, s *State) *job.Job {
			s.add(t, 2, "status: in-progress", "")
			s.Files.PRs = map[int]merge.PRSnapshot{1: green(false)}
			return s.add(t, 1, "status: merging\nmerges_after: [\"00002\"]", "")
		}, "", ticket.ID{}, nil},
		{"auto-accept on an unapproved tip", func(t *testing.T, s *State) *job.Job {
			s.autoAccept(merge.AutoUnapproved, "tip abc isn't approved")
			return s.add(t, 1, "status: merging", "")
		}, "auto-accept held: tip abc isn't approved; send it back for grading and review, or accept it by hand", ticket.ID{},
			[]Action{ActionLog, ActionMerge}},
		{"auto-accept push refused", func(t *testing.T, s *State) *job.Job {
			s.autoAccept(merge.AutoPushFailed, "main is frozen")
			return s.add(t, 1, "status: merging", "")
		}, "auto-accept push failed: main is frozen; fix it and accept by hand", ticket.ID{}, []Action{ActionLog, ActionMerge}},
		{"auto-accept landing", func(t *testing.T, s *State) *job.Job {
			s.autoAccept(merge.AutoLanding, "")
			return s.add(t, 1, "status: merging", "")
		}, "", ticket.ID{}, nil},
		{"open proposals", func(t *testing.T, s *State) *job.Job {
			s.Files.Proposals = map[int][]*proposal.Proposal{1: {{Status: proposal.Open}, {Status: proposal.Open}, {Status: proposal.Closed}}}
			s.Files.Reports = map[int]Report{1: {Conclusion: "Use\nwatch."}}
			return s.add(t, 1, "status: done\nkind: spike", "")
		}, "2 proposals to triage: Use watch.", ticket.ID{}, []Action{ActionBrainstorm, ActionCloseAll, ActionReport}},
		{"every proposal closed", func(t *testing.T, s *State) *job.Job {
			s.Files.Proposals = map[int][]*proposal.Proposal{1: {{Status: proposal.Closed}}}
			return s.add(t, 1, "status: done\nkind: spike", "")
		}, "", ticket.ID{}, nil},
		{"bounced PR", func(t *testing.T, s *State) *job.Job {
			snap := green(false)
			snap.Bounced = "has conflicts"
			s.Files.PRs = map[int]merge.PRSnapshot{1: snap}
			s.worker(1, "t1")
			return s.add(t, 1, "status: in-progress", "")
		}, "PR #7 bounced: has conflicts", ticket.ID{}, []Action{ActionFocus, ActionOpenPR}},
		{"PR waiting for review", func(t *testing.T, s *State) *job.Job {
			s.Files.PRs = map[int]merge.PRSnapshot{1: waitingReview()}
			return s.add(t, 1, "status: merging", "")
		}, "PR #7 is " + merge.StatusWaitingReview, ticket.ID{}, []Action{ActionMerge, ActionOpenPR}},
		{"green PR waiting for a merge", func(t *testing.T, s *State) *job.Job {
			s.Files.PRs = map[int]merge.PRSnapshot{1: green(false)}
			return s.add(t, 1, "status: merging", "")
		}, "PR #7 is all green and waits for a merge", ticket.ID{}, []Action{ActionMerge, ActionOpenPR}},
		{"green PR with auto-merge", func(t *testing.T, s *State) *job.Job {
			s.Files.PRs = map[int]merge.PRSnapshot{1: green(true)}
			return s.add(t, 1, "status: merging", "")
		}, "", ticket.ID{}, nil},
		{"merged PR of a job still merging gets no merge callout", func(t *testing.T, s *State) *job.Job {
			snap := green(false)
			snap.State = merge.StateMerged
			s.Files.PRs = map[int]merge.PRSnapshot{1: snap}
			return s.add(t, 1, "status: merging", "")
		}, "", ticket.ID{}, nil},
		{"closed PR of a merging job gets no review callout", func(t *testing.T, s *State) *job.Job {
			snap := waitingReview()
			snap.State = merge.StateClosed
			s.Files.PRs = map[int]merge.PRSnapshot{1: snap}
			return s.add(t, 1, "status: merging", "")
		}, "", ticket.ID{}, nil},
		{"a held job", func(t *testing.T, s *State) *job.Job {
			s.hold(0, reconcile.Wait{ID: ticket.JobID(1), Kind: reconcile.WaitOverlap, On: []ticket.ID{ticket.JobID(3)}})
			return s.add(t, 1, "status: ready", "")
		}, "", ticket.ID{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newState()
			f := tc.setup(t, s)
			c, ok := s.Callout(f)
			if ok != (tc.want != "") || c.Text != tc.want || c.On != tc.on {
				t.Errorf("Callout = %q on %v, %v; want %q on %v", c.Text, c.On, ok, tc.want, tc.on)
			}
			if !slices.Equal(c.Actions, tc.acts) {
				t.Errorf("actions = %v, want %v", c.Actions, tc.acts)
			}
			for _, a := range c.Actions {
				if !slices.Contains(s.Actions(f), a) {
					t.Errorf("callout action %s isn't one of the job's %v", a, s.Actions(f))
				}
			}
			if got := s.Section(f) == NeedsYou; got != ok {
				t.Errorf("under Needs you = %v with callout %v", got, ok)
			}
		})
	}
}

// The section and the actions of a job in each status, with nothing else to say about it.
func TestSectionAndActions(t *testing.T) {
	for _, tc := range []struct {
		status  ticket.Status
		section Section
		acts    []Action
	}{
		{ticket.Draft, Drafts, []Action{ActionReady, ActionBrainstorm, ActionLog}},
		{ticket.Ready, Queued, []Action{ActionPark, ActionLog, ActionFail}},
		{ticket.InProgress, Running, []Action{ActionTell, ActionLog, ActionFail}},
		{ticket.NeedsInput, Running, []Action{ActionAnswer, ActionLog, ActionFail}},
		{ticket.Grading, Running, []Action{ActionLog, ActionFail}},
		{ticket.Review, Running, []Action{ActionLog, ActionFail, ActionWaive}},
		{ticket.Merging, Running, []Action{ActionLog, ActionFail, ActionMerge}},
		{ticket.Failed, NeedsYou, []Action{ActionLog, ActionRetry}},
		{ticket.Done, Done, []Action{ActionLog}},
		{ticket.Superseded, Done, []Action{ActionLog}},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			s := newState()
			s.moved(1, "ready", "in-progress", "")
			f := s.add(t, 1, "status: "+string(tc.status), "")
			if got := s.Section(f); got != tc.section {
				t.Errorf("section = %s, want %s", got, tc.section)
			}
			if got := s.Actions(f); !slices.Equal(got, tc.acts) {
				t.Errorf("actions = %v, want %v", got, tc.acts)
			}
		})
	}
}

// The actions that depend on more than the status.
func TestActionsByFacts(t *testing.T) {
	s := newState()
	failed := s.add(t, 1, "status: failed", "")
	if !slices.Contains(s.Actions(failed), ActionPark) {
		t.Error("a failed job never dispatched can be parked")
	}
	merging := s.add(t, 2, "status: merging\npr: "+prURL+"\nworker: t9\nrefs: [\"https://tracker.example/T-1\"]", "")
	s.Config.Preview.Build = []string{"just", "build"}
	want := []Action{ActionFocus, ActionLog, ActionFail, ActionMerge, ActionRebuildPreview, ActionRedeliverPreview, ActionOpenPR, ActionTracker}
	if got := s.Actions(merging); !slices.Equal(got, want) {
		t.Errorf("actions = %v, want %v", got, want)
	}
	if len(AllActions) != 18 || Sections[0] != NeedsYou {
		t.Errorf("AllActions has %d actions, Sections %v", len(AllActions), Sections)
	}
}

func TestHeld(t *testing.T) {
	id := ticket.JobID(1)
	for _, tc := range []struct {
		wait reconcile.Wait
		want string
	}{
		{reconcile.Wait{ID: id, Kind: reconcile.WaitOverlap, On: []ticket.ID{ticket.JobID(2), ticket.JobID(3)}}, "touches overlap 00002 00003"},
		{reconcile.Wait{ID: id, Kind: reconcile.WaitBackoff, Until: now}, "retrying at 15:04:05"},
		{reconcile.Wait{ID: id, Kind: reconcile.WaitGoal, Reason: "goal port held: budget"}, "goal port held: budget"},
	} {
		s := newState()
		f := s.add(t, 1, "status: ready", "")
		s.hold(time.Minute, tc.wait)
		h, ok := s.Held(f)
		if !ok || h.Text != tc.want || h.Stale || !h.Since.Equal(now.Add(-time.Minute)) {
			t.Errorf("Held = %+v, %v; want %q", h, ok, tc.want)
		}
		s.hold(StaleDecision+time.Second, tc.wait)
		if h, _ := s.Held(f); !h.Stale {
			t.Errorf("%s: not stale after %s", tc.want, StaleDecision)
		}
		// The front end's own newer pass wins.
		s.Pass = &reconcile.Pass{At: now}
		if h, ok := s.Held(f); ok {
			t.Errorf("held by an older record: %+v", h)
		}
	}
}

// The board's own pass, newer than the record, says what holds a job; the record says since when, as
// long as the waits are the same. A pass that failed says nothing.
func TestHeldByOwnPass(t *testing.T) {
	wait := func(serial int, kind reconcile.WaitKind, reason string) reconcile.Wait {
		return reconcile.Wait{ID: ticket.JobID(serial), Kind: kind, Reason: reason}
	}
	held := wait(1, reconcile.WaitGoal, "goal port held: budget")
	recorded, passed := now.Add(-time.Minute), now.Add(-time.Second)
	for _, tc := range []struct {
		name  string
		pass  reconcile.Pass
		since time.Time
		text  string
	}{
		{"a failed pass is ignored", reconcile.Pass{Err: errors.New("core: down")}, recorded, held.Reason},
		{"the same waits keep the record's since", reconcile.Pass{Waiting: []reconcile.Wait{held}}, recorded, held.Reason},
		{"another reason starts a new since", reconcile.Pass{Waiting: []reconcile.Wait{wait(1, held.Kind, "goal port held: person")}},
			passed, "goal port held: person"},
		{"another kind starts a new since", reconcile.Pass{Waiting: []reconcile.Wait{wait(1, reconcile.WaitShare, held.Reason)}},
			passed, held.Reason},
		{"one more wait starts a new since", reconcile.Pass{Waiting: []reconcile.Wait{held, wait(2, held.Kind, held.Reason)}},
			passed, held.Reason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newState()
			f := s.add(t, 1, "status: ready", "")
			s.hold(time.Minute, held)
			tc.pass.At = passed
			s.Pass = &tc.pass
			h, ok := s.Held(f)
			if !ok || h.Text != tc.text || !h.Since.Equal(tc.since) {
				t.Errorf("Held = %q since %s, %v; want %q since %s", h.Text, h.Since, ok, tc.text, tc.since)
			}
		})
	}
}

// Of two terminals equal in every other way, the newer one is the job's worker, whatever their addresses.
func TestWorkerIsNewestOfEquals(t *testing.T) {
	for _, newest := range []string{"t1", "t2"} {
		s := newState()
		f := s.add(t, 1, "status: in-progress", "")
		for _, addr := range []string{"t1", "t2"} {
			s.worker(1, addr)
			term := s.Mirror.Terminals[addr]
			term.State, term.CreatedMS = hc.StateLive, 1000
			if addr == newest {
				term.CreatedMS = 2000
			}
			s.Mirror.Terminals[addr] = term
		}
		if w, ok := s.Worker(f); !ok || w.Address != newest {
			t.Errorf("worker = %q, %v; want the newer %s", w.Address, ok, newest)
		}
	}
}

// A review's second round starts with the first one's records still there: they count for nothing.
func TestEarlierRoundRecordsIgnored(t *testing.T) {
	s := newState()
	f := s.add(t, 1, "status: review", "")
	s.moved(1, "grading", "review", "")
	s.moved(1, "review", "in-progress", "")
	s.moved(1, "grading", "review", "")
	names := s.ReviewerNames(f)
	if len(names) < 2 {
		t.Fatalf("%d reviewers", len(names))
	}
	s.Files.Reviews = map[int]Review{1: {Records: map[string]review.Record{
		names[0]:     {Round: 1, State: "ok"},
		names[1]:     {Round: 1, Waiting: "no free slot"},
		review.Judge: {Round: 1, State: review.Running},
	}}}
	for _, name := range []string{names[0], review.Judge} {
		if rec, ok := s.RoundRecord(f, name); ok {
			t.Errorf("round 2 has %s's record of round %d", name, rec.Round)
		}
	}
	if w := s.SlotWait(f, names[1]); w != "" {
		t.Errorf("round 2 waits as round 1 did: %q", w)
	}
	if l, want := s.Line(f), fmt.Sprintf("reviewing 0/%d", len(names)); l.String() != want {
		t.Errorf("Line = %q, want %q", l, want)
	}
}

func TestLine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, s *State) *job.Job
		kind  LineKind
		want  string
		tone  Tone
	}{
		{"failed", func(t *testing.T, s *State) *job.Job { return s.add(t, 1, "status: failed", "") }, LineFailed, "failed", ToneBad},
		{"superseded", func(t *testing.T, s *State) *job.Job {
			return s.add(t, 1, "status: superseded\nsuperseded_by: [\"00002\", \"00003\"]", "")
		}, LineSuperseded, "superseded by 00002, 00003", ToneMuted},
		{"held", func(t *testing.T, s *State) *job.Job {
			s.hold(time.Hour, reconcile.Wait{ID: ticket.JobID(1), Kind: reconcile.WaitOverlap, On: []ticket.ID{ticket.JobID(3)}})
			return s.add(t, 1, "status: ready", "")
		}, LineHeld, "held: touches overlap 00003 (stale)", ToneWaiting},
		{"blocked", func(t *testing.T, s *State) *job.Job {
			s.add(t, 2, "status: done", "")
			return s.add(t, 1, "status: ready\nblocked_by: [\"00002\", \"00003\"]", "")
		}, LineBlocked, "blocked by 00003", ToneWarn},
		{"merges after", func(t *testing.T, s *State) *job.Job {
			return s.add(t, 1, "status: merging\nmerges_after: [\"00003\"]", "")
		}, LineMergeWaiting, "waiting on 00003", ToneWorking},
		{"needs input", func(t *testing.T, s *State) *job.Job { return s.add(t, 1, "status: needs-input", "") }, LineNeedsInput, "needs input", ToneWarn},
		{"auto-accept", func(t *testing.T, s *State) *job.Job {
			s.autoAccept(merge.AutoBusy, "")
			return s.add(t, 1, "status: merging", "")
		}, LineAutoAccept, merge.AutoLabelBusy, ToneWaiting},
		{"PR", func(t *testing.T, s *State) *job.Job {
			s.Files.PRs = map[int]merge.PRSnapshot{1: green(false)}
			return s.add(t, 1, "status: merging", "")
		}, LinePR, "PR #7 · all green", ToneGood},
		{"another PR than the snapshot's gets no PR line", func(t *testing.T, s *State) *job.Job {
			s.Files.PRs = map[int]merge.PRSnapshot{1: green(false)}
			return s.add(t, 1, "status: merging\npr: https://github.com/o/r/pull/8", "")
		}, "", "", ""},
		{"bounced PR", func(t *testing.T, s *State) *job.Job {
			s.Files.PRs = map[int]merge.PRSnapshot{1: {URL: prURL, Bounced: "has conflicts"}}
			return s.add(t, 1, "status: in-progress", "")
		}, LinePR, "PR bounced: has conflicts", ToneBad},
		{"reviewing", func(t *testing.T, s *State) *job.Job {
			s.moved(1, "grading", "review", "")
			s.Files.Reviews = map[int]Review{1: {Records: map[string]review.Record{"a": {Round: 1, Waiting: "no free slot"}, "b": {Round: 1, State: "ok"}}}}
			f := s.add(t, 1, "status: review", "")
			if n := len(s.ReviewerNames(f)); n < 2 {
				t.Fatalf("%d reviewers", n)
			}
			return f
		}, LineReviewing, "", ToneWorking},
		{"judging", func(t *testing.T, s *State) *job.Job {
			s.moved(1, "grading", "review", "")
			s.Files.Reviews = map[int]Review{1: {Records: map[string]review.Record{review.Judge: {Round: 1, State: review.Running}}}}
			return s.add(t, 1, "status: review", "")
		}, LineJudging, "judging", ToneWorking},
		{"sent back", func(t *testing.T, s *State) *job.Job {
			s.Config.MaxReviewRounds = 2
			s.moved(1, "grading", "review", "")
			s.moved(1, "review", "in-progress", "")
			return s.add(t, 1, "status: in-progress", "")
		}, LineSentBack, "changes requested (round 1/2)", ToneWarn},
		{"no worker", func(t *testing.T, s *State) *job.Job { return s.add(t, 1, "status: in-progress", "") }, LineNoWorker, "no worker", ToneBad},
		{"no worker, core down", func(t *testing.T, s *State) *job.Job {
			s.CoreUp = false
			return s.add(t, 1, "status: in-progress", "")
		}, "", "", ""},
		{"conclusion", func(t *testing.T, s *State) *job.Job {
			s.Files.Reports = map[int]Report{1: {Conclusion: "Use watch."}}
			return s.add(t, 1, "status: done\nkind: spike", "")
		}, LineConclusion, "Use watch.", ToneMuted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newState()
			l := s.Line(tc.setup(t, s))
			if tc.name == "reviewing" {
				n := len(s.ReviewerNames(s.Job(1)))
				tc.want = fmt.Sprintf("reviewing 1/%d · no free slot", n)
			}
			if l.Kind != tc.kind || l.String() != tc.want || l.Tone != tc.tone {
				t.Errorf("Line = %s %q %s; want %s %q %s", l.Kind, l, l.Tone, tc.kind, tc.want, tc.tone)
			}
		})
	}
}

func TestPR(t *testing.T) {
	s := newState()
	if pr, ok := s.PR(s.add(t, 1, "status: merging", "")); ok {
		t.Errorf("PR of a job without one: %+v", pr)
	}
	f := s.add(t, 1, "status: merging\npr: "+prURL, "")
	if pr, ok := s.PR(f); !ok || pr != (PR{Name: "PR", URL: prURL, Tone: ToneMuted}) {
		t.Errorf("unread PR = %+v, %v", pr, ok)
	}
	snap := waitingReview()
	snap.AutoMerge, snap.CheckedAt = true, now.Add(-time.Hour)
	s.Files.PRs = map[int]merge.PRSnapshot{1: snap}
	want := PR{Name: "PR #7", URL: prURL, Text: merge.StatusWaitingReview, Tone: ToneWaiting, AutoMerge: true, Stale: true}
	if pr, _ := s.PR(f); pr != want {
		t.Errorf("PR = %+v, want %+v", pr, want)
	}
	snap.Bounced = "has conflicts"
	s.Files.PRs[1] = snap
	if pr, _ := s.PR(f); pr.Text != "bounced: has conflicts" || pr.Tone != ToneBad || pr.Stale {
		t.Errorf("bounced PR = %+v", pr)
	}
}
