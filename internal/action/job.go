package action

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

// ReadyJobResult says what ReadyJob moved.
type ReadyJobResult struct {
	// Event is the job's transition to ready.
	Event events.Event
	// Tickets are the draft tickets readied with it.
	Tickets []ticket.ID
}

func (r ReadyJobResult) String() string {
	s := "s"
	if len(r.Tickets) == 1 {
		s = ""
	}
	return fmt.Sprintf("%s: %s → %s (%d draft ticket%s readied)", r.Event.Ticket, r.Event.From, r.Event.To, len(r.Tickets), s)
}

// ReadyJob moves a draft or failed job to ready together with every draft ticket in it,
// in one update under the ticket lock (`rotor job ready`, board key r on a job row). Done
// and already ready tickets are left alone. The concern inbox is never readied. Each readied
// ticket and the job get an event in the log. repos are the project's repos' names
// (config.Project.Names): a job whose repo field names none of them is refused, and so is one
// whose merges_after job.CheckMergesAfter refuses. tracker is the project's [tracker] key pattern
// ("" with none): a job whose refs or closes job.CheckRefs refuses is refused too.
func ReadyJob(data string, repos []string, tracker string, actor ticket.Actor, serial int) (ReadyJobResult, error) {
	// Check here for a clear refusal; Transition checks the move again under the lock.
	f, err := job.Find(data, serial)
	if err != nil {
		return ReadyJobResult{}, err
	}
	if err := readiable(f, repos, actor); err != nil {
		return ReadyJobResult{}, err
	}
	if err := job.CheckRefs(f, tracker); err != nil {
		return ReadyJobResult{}, err
	}
	if err := job.CheckGoal(data, f); err != nil {
		return ReadyJobResult{}, err
	}
	store, err := job.Load(data)
	if err != nil {
		return ReadyJobResult{}, err
	}
	if err := job.CheckMergesAfter(f, store.Jobs); err != nil {
		return ReadyJobResult{}, err
	}
	if err := job.CheckNotSuperseded(f, store.Jobs); err != nil {
		return ReadyJobResult{}, err
	}
	var res ReadyJobResult
	_, ev, err := job.Transition(data, job.Request{
		Serial: serial, To: ticket.Ready, Actor: actor,
		Edit: func(f *job.Job) error {
			var drafts []*ticket.Ticket
			for _, t := range f.Tickets {
				if t.Status != ticket.Draft {
					continue
				}
				if err := ticket.Check(t.Status, ticket.Ready, actor); err != nil {
					return fmt.Errorf("ticket %s: %w", t.ID, err)
				}
				drafts = append(drafts, t)
			}
			for _, t := range drafts {
				t.SetStatus(ticket.Ready)
				if err := ticket.WriteFile(t); err != nil {
					return err
				}
				res.Tickets = append(res.Tickets, t.ID)
				if err := events.Append(data, events.Event{
					TS: time.Now().UTC(), Ticket: t.ID.String(), From: string(ticket.Draft),
					To: string(ticket.Ready), Actor: string(actor), Detail: "readied with job " + f.ID(),
				}); err != nil {
					return fmt.Errorf("ticket %s written but event not logged: %w", t.ID, err)
				}
			}
			return nil
		},
	})
	res.Event = ev
	return res, err
}

// NewJob creates a draft job (`rotor job new`, job.New): the next serial, picked under the
// ticket lock, and a spec.md skeleton for the kind. repos are the project's repos' names: a repo
// naming none of them is refused. A goal director's tick passes its goal and tick in req, which
// stamps the job's goal and created_by.
func NewJob(data string, repos []string, req job.NewRequest) (*job.Job, error) {
	if req.Repo != "" && !slices.Contains(repos, req.Repo) {
		return nil, fmt.Errorf("the project has no repo %q (repos: %s)", req.Repo, strings.Join(repos, ", "))
	}
	f, _, err := job.New(data, req)
	return f, err
}

// readiable refuses a job ReadyJob must not move, saying why.
// The actor is checked by Transition, under the lock.
func readiable(f *job.Job, repos []string, actor ticket.Actor) error {
	if err := job.Check(f.Kind, f.Status, ticket.Ready, actor); errors.Is(err, job.ErrNeverMoves) {
		return fmt.Errorf("job %s %w", f.ID(), err)
	}
	if f.Status != ticket.Draft && f.Status != ticket.Failed {
		return fmt.Errorf("job %s is %s: only a draft or failed job can be readied", f.ID(), f.Status)
	}
	if f.Repo != "" && !slices.Contains(repos, f.Repo) {
		return fmt.Errorf("job %s names repo %q, which the project doesn't have (repos: %s): fix its repo field before readying",
			f.ID(), f.Repo, strings.Join(repos, ", "))
	}
	p := f.Playbook()
	if missing := job.MissingSections(f); len(missing) > 0 {
		heads := make([]string, len(missing))
		for i, m := range missing {
			heads[i] = `"## ` + m + `"`
		}
		return fmt.Errorf("job %s is a %s and its spec has no %s section: add it before readying",
			f.ID(), p.Kind, strings.Join(heads, ", "))
	}
	if p.Tickets == job.TicketsRequired && len(f.Tickets) == 0 {
		return fmt.Errorf("job %s has no tickets: a %s needs at least one before it can be readied", f.ID(), p.Kind)
	}
	if p.Tickets == job.TicketsNone && len(f.Tickets) > 0 {
		return fmt.Errorf("job %s is a %s and has ticket files: a %s has questions, not tickets; remove its issues/ before readying",
			f.ID(), p.Kind, p.Kind)
	}
	if len(f.SpecTouches) > 0 && len(f.Tickets) > 0 {
		return fmt.Errorf("job %s has tickets and touches in its spec: touches belong on its tickets; remove them from the spec before readying",
			f.ID())
	}
	if p.NeedsTouches && len(f.Tickets) == 0 && len(f.SpecTouches) == 0 {
		return fmt.Errorf("job %s is a %s with no tickets and no touches, so its changes would go unchecked: add touches to its spec or write a ticket before readying",
			f.ID(), p.Kind)
	}
	return nil
}

// AnswerJob records text as the answer to a needs-input job's question, beside the question
// (in the ticket it was asked on, else in the spec), moves the job back to in-progress
// (`rotor job answer`, board key a on a job row) and relays the answer to its worker as
// Answer does for a ticket: at once if the worker is idle, else saved under ticket.AnswerPath for
// the job's ticket.JobID, for DeliverAnswers or a redispatch. Only the transition can fail
// AnswerJob; what happened to the relay is in the result.
func AnswerJob(ctx context.Context, data string, core hc.API, actor ticket.Actor, serial int, text string) (AnswerResult, error) {
	text, err := AnswerText(text)
	if err != nil {
		return AnswerResult{}, err
	}
	f, ev, err := job.Transition(data, job.Request{
		Serial: serial, From: ticket.NeedsInput, To: ticket.InProgress, Actor: actor, Detail: text,
		Edit: func(f *job.Job) error {
			_, err := job.RecordAnswer(f, text)
			return err
		},
	})
	if err != nil {
		return AnswerResult{}, err
	}
	return relayAnswer(ctx, data, core, actor, jobRecipient(f), text, ev)
}

// JobRelayMessage is what job serial's worker is sent when its question is answered.
func JobRelayMessage(serial int, answer string) string {
	return fmt.Sprintf("rotor: your question on job %s was answered (it is also under ## Answer in the ticket you asked it on, or in the spec):\n\n%s\n\nThe job is in progress again: carry on.",
		job.FormatSerial(serial), answer)
}

func jobRecipient(f *job.Job) recipient {
	return recipient{id: ticket.JobID(f.Serial), worker: f.Worker, what: "the job",
		message: func(a string) string { return JobRelayMessage(f.Serial, a) }}
}

// ParkJobResult says what ParkJob moved.
type ParkJobResult struct {
	// Event is the job's transition to draft.
	Event events.Event
	// Tickets are the ready tickets parked with it.
	Tickets []ticket.ID
}

func (r ParkJobResult) String() string {
	s := "s"
	if len(r.Tickets) == 1 {
		s = ""
	}
	return fmt.Sprintf("%s: %s → %s (%d ready ticket%s parked)", r.Event.Ticket, r.Event.From, r.Event.To, len(r.Tickets), s)
}

// ParkJob moves a ready or failed job rotor has never dispatched back to draft together with every
// ready ticket in it, in one update under the ticket lock (`rotor job park`, board key P), so a
// parked job is exactly a draft again: readying it later is an ordinary ready, not a retry. It
// refuses a job in any other status and one that has been dispatched before (a ready → in-progress
// event in the log), which has a branch, a worktree or commits: a ready one is failed instead, a
// failed one retried. Transition checks the status (From) again under the lock, so a job moved
// meanwhile is refused cleanly.
func ParkJob(data string, actor ticket.Actor, serial int) (ParkJobResult, error) {
	f, err := job.Find(data, serial)
	if err != nil {
		return ParkJobResult{}, err
	}
	if err := job.Check(f.Kind, f.Status, ticket.Draft, actor); errors.Is(err, job.ErrNeverMoves) {
		return ParkJobResult{}, fmt.Errorf("job %s %w", f.ID(), err)
	}
	if f.Status != ticket.Ready && f.Status != ticket.Failed {
		return ParkJobResult{}, fmt.Errorf("job %s is %s: only a ready or failed job can be parked", f.ID(), f.Status)
	}
	evs, err := events.Read(data)
	if err != nil {
		return ParkJobResult{}, err
	}
	if job.Dispatched(evs, serial) {
		instead := fmt.Sprintf("run `rotor job fail %s` to hold it instead", f.ID())
		if f.Status == ticket.Failed {
			instead = fmt.Sprintf("run `rotor job retry %s` to resume it, or `rotor job retry --fresh %s` to start over", f.ID(), f.ID())
		}
		return ParkJobResult{}, fmt.Errorf("job %s has been dispatched before, so it has a branch, a worktree or commits: only a never-dispatched job can be parked; %s",
			f.ID(), instead)
	}
	var res ParkJobResult
	_, ev, err := job.Transition(data, job.Request{
		Serial: serial, From: f.Status, To: ticket.Draft, Actor: actor,
		Edit: func(f *job.Job) error {
			var ready []*ticket.Ticket
			for _, t := range f.Tickets {
				if t.Status != ticket.Ready {
					continue
				}
				if err := ticket.Check(t.Status, ticket.Draft, actor); err != nil {
					return fmt.Errorf("ticket %s: %w", t.ID, err)
				}
				ready = append(ready, t)
			}
			for _, t := range ready {
				t.SetStatus(ticket.Draft)
				if err := ticket.WriteFile(t); err != nil {
					return err
				}
				res.Tickets = append(res.Tickets, t.ID)
				if err := events.Append(data, events.Event{
					TS: time.Now().UTC(), Ticket: t.ID.String(), From: string(ticket.Ready),
					To: string(ticket.Draft), Actor: string(actor), Detail: "parked with job " + f.ID(),
				}); err != nil {
					return fmt.Errorf("ticket %s written but event not logged: %w", t.ID, err)
				}
			}
			return nil
		},
	})
	res.Event = ev
	return res, err
}

// FailJob moves a job to failed (`rotor job fail`, board key x on a job card),
// recording reason in the event log.
func FailJob(data string, actor ticket.Actor, serial int, reason string) (events.Event, error) {
	_, ev, err := job.Transition(data, job.Request{Serial: serial, To: ticket.Failed, Actor: actor, Detail: reason})
	return ev, err
}

// SupersedeJob moves failed job serial to superseded (`rotor job supersede`), writing by as its
// superseded_by in the same transition (repeats dropped): the jobs that replace it, which its dependents then wait
// on instead (job.Resolved). It refuses an empty by, a job in by that doesn't exist or is serial
// itself, and a cycle of supersessions (job.CheckSupersede); the rules allow it only from failed,
// to a person or the director (on its own jobs: the caller checks DirectorMay). The reconciler then
// reaps it, backing up its branch.
func SupersedeJob(data string, actor ticket.Actor, serial int, by []int) (events.Event, error) {
	store, err := job.Load(data)
	if err != nil {
		return events.Event{}, err
	}
	by = union(nil, by) // repeats dropped
	if err := job.CheckSupersede(serial, by, store.Jobs); err != nil {
		return events.Event{}, err
	}
	_, ev, err := job.Transition(data, job.Request{
		Serial: serial, From: ticket.Failed, To: ticket.Superseded, Actor: actor,
		Detail: "superseded by " + job.SerialsText(by),
		Edit:   func(f *job.Job) error { f.SetSupersededBy(by); return nil },
	})
	return ev, err
}

// RetryJob sends a failed job back to ready with its attempts reset, readying its draft
// tickets with it as ReadyJob does (`rotor job retry`, board key R on a job card). It refuses a
// job that isn't failed: a draft one is readied, not retried. Its next dispatch resumes it on its
// branch and worktree (reconcile.Retries, (*dispatch.Dispatcher).ResumeJob); RetryFresh starts
// over instead.
func RetryJob(data string, repos []string, tracker string, actor ticket.Actor, serial int) (ReadyJobResult, error) {
	f, err := job.Find(data, serial)
	if err != nil {
		return ReadyJobResult{}, err
	}
	if f.Status != ticket.Failed {
		return ReadyJobResult{}, fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, ticket.Failed)
	}
	return ReadyJob(data, repos, tracker, actor, serial)
}

// RetryFresh is a retry that starts over (`rotor job retry --fresh`): it reaps failed job serial
// with d first (Reap: its terminals, worktree and review worktrees go, and a branch with commits of
// its own is backed up rather than deleted), then readies it as RetryJob does, so the next
// dispatch cuts a fresh branch. It returns the reap's line ("" when it failed before removing
// anything). The caller holds the board lock, as for Reap.
func RetryFresh(ctx context.Context, d *dispatch.Dispatcher, repos []string, tracker string, actor ticket.Actor, serial int) (ReadyJobResult, string, error) {
	data := d.Config.Data
	f, err := job.Find(data, serial)
	if err != nil {
		return ReadyJobResult{}, "", err
	}
	if f.Status != ticket.Failed {
		return ReadyJobResult{}, "", fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, ticket.Failed)
	}
	_, reaped, err := Reap(ctx, d, serial, dispatch.ReapOptions{})
	if err != nil {
		return ReadyJobResult{}, reaped, fmt.Errorf("reap %s: %w", f.ID(), err)
	}
	res, err := RetryJob(data, repos, tracker, actor, serial)
	return res, reaped, err
}

// WaivedDetail starts the detail of a waive's transition to merging: "waived: <reason>".
const WaivedDetail = "waived: "

// ReviewStopper removes what review left of a job that left review by a waive: its review
// agents, worktrees and records ((*review.Stage).Stop).
type ReviewStopper interface {
	Stop(ctx context.Context, f *job.Job) ([]string, error)
}

// WaiveResult says what WaiveJob did.
type WaiveResult struct {
	// Event is the job's transition to merging.
	Event events.Event
	// Waived is how many blocking findings of the last report were waived.
	Waived int
	// Stopped notes what stopping review left (failed teardowns, or why nothing was stopped);
	// empty when review was stopped cleanly.
	Stopped []string
}

func (r WaiveResult) String() string {
	s := fmt.Sprintf("%s: %s → %s (review waived", r.Event.Ticket, r.Event.From, r.Event.To)
	switch r.Waived {
	case 0:
	case 1:
		s += ", 1 blocking finding"
	default:
		s += fmt.Sprintf(", %d blocking findings", r.Waived)
	}
	s += ")"
	if len(r.Stopped) > 0 {
		s += "; " + strings.Join(r.Stopped, "; ")
	}
	return s
}

// PersonOnly refuses an agent: only a person waives review. getenv is os.Getenv; an agent is
// told apart by $ROTOR_ROLE (mgmt, the planner) or $ROTOR_JOB (a worker). It is a guard against
// an agent waiving by mistake, not security.
func PersonOnly(getenv func(string) string, what string) error {
	for _, v := range []string{role.Env, dispatch.EnvJob} {
		if getenv(v) != "" {
			return fmt.Errorf("only a person may %s: $%s is set, so this is an agent; ask the person to run it", what, v)
		}
	}
	return nil
}

// WaiveJob is a person's "merge it anyway" (`rotor job waive`, board key W): it moves a job in
// review, or one that failed at review, to merging with reason logged on the transition
// ("waived: <reason>") and recorded on the job's last report (review.Waive), whose blocking
// findings the PR body then lists as waived. Then stop, if not nil, removes what review left of
// the job, on app.Rollback: the job has moved by then, so a failure there is a note in the result,
// not an error. A job in any other status, or failed anywhere but review, is refused.
func WaiveJob(ctx context.Context, data string, actor ticket.Actor, serial int, reason string, stop ReviewStopper) (WaiveResult, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return WaiveResult{}, errors.New("give a reason for waiving review: it goes in the event log and the PR body")
	}
	f, err := job.Find(data, serial)
	if err != nil {
		return WaiveResult{}, err
	}
	if f.Status != ticket.Review && f.Status != ticket.Failed {
		return WaiveResult{}, fmt.Errorf("job %s is %s: only a job in %s, or failed at %s, can be waived",
			f.ID(), f.Status, ticket.Review, ticket.Review)
	}
	var res WaiveResult
	moved, ev, err := job.Transition(data, job.Request{
		Serial: serial, From: f.Status, To: ticket.Merging, Actor: actor, Detail: WaivedDetail + reason,
		Edit: func(f *job.Job) error {
			if err := review.Waive(data, f.Serial, reason, time.Now()); err != nil {
				return fmt.Errorf("record the waiver: %w", err)
			}
			rep, _, err := review.LoadReport(data, f.Serial)
			res.Waived = len(rep.With(review.Blocking))
			return err
		},
	})
	res.Event = ev
	if err != nil {
		return res, err
	}
	if stop != nil {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		notes, err := stop.Stop(cleanup, moved)
		res.Stopped = append(res.Stopped, notes...)
		if err != nil {
			res.Stopped = append(res.Stopped, "review not fully stopped ("+err.Error()+"): rotor reap removes what is left")
		}
	}
	return res, nil
}
