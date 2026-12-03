package reconcile

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Effects carries out actions. Live is the real one; tests use fakes. Every action also takes a
// feature, as its ticket.FeatureID.
type Effects interface {
	Dispatch(ctx context.Context, id ticket.ID) error
	Redispatch(ctx context.Context, id ticket.ID, reason string) error
	// Reap removes what a done ticket or feature left behind and describes it ("" if nothing was
	// there).
	Reap(ctx context.Context, id ticket.ID) (string, error)
	Fail(ctx context.Context, id ticket.ID, reason string) error
}

// Grader takes the next grading step on a grading ticket or feature (grade.Grader): start graders,
// or act on their verdicts. It returns a detail for the event log, or "" when it did nothing worth logging.
type Grader interface {
	Grade(ctx context.Context, id ticket.ID) (string, error)
}

// ReviewWatcher takes the next merge-policy step on a review ticket or feature (review.Watcher):
// opens its PR, moves it when the PR is merged or closed, or (merge_policy local) says it waits to be
// accepted. It returns a detail for the event log, or "" when nothing changed.
type ReviewWatcher interface {
	WatchReview(ctx context.Context, id ticket.ID) (string, error)
}

// AnswerRelay hands over answers that waited because their worker was busy or gone (ticket 08).
// A pass runs it after its actions and reports each answer it delivered or dropped, as an outcome
// of kind DeliverAnswer; it logs them itself.
type AnswerRelay interface {
	DeliverAnswers(ctx context.Context) []Outcome
}

// DeliverAnswer is the kind of an AnswerRelay outcome.
const DeliverAnswer Kind = "deliver-answer"

// EscalationRelay queues escalations to mgmt and delivers waiting ones (ticket 11). A pass runs it
// after the answers and reports what it delivered or dropped, as outcomes of kind Escalate; it logs
// them itself. Because it derives escalations from the ticket files and event log, it sees every
// failure, whichever code path made it.
type EscalationRelay interface {
	Escalate(ctx context.Context) []Outcome
}

// Escalate is the kind of an EscalationRelay outcome. Its Reason names the escalation.
const Escalate Kind = "escalate"

// Worktrees lists a repository's worktrees (gitx.Git does).
type Worktrees interface {
	Worktrees(ctx context.Context, dir string) ([]string, error)
}

// Live carries out actions with a Dispatcher and ticket transitions.
type Live struct {
	D *dispatch.Dispatcher
}

// Dispatch starts a worker on a ready ticket or feature.
func (l Live) Dispatch(ctx context.Context, id ticket.ID) error {
	var err error
	if id.IsFeature() {
		_, err = l.D.DispatchFeature(ctx, id.Feature)
	} else {
		_, err = l.D.Dispatch(ctx, id)
	}
	return err
}

// Redispatch replaces a ticket's or feature's dead worker on the same branch.
func (l Live) Redispatch(ctx context.Context, id ticket.ID, reason string) error {
	var err error
	if id.IsFeature() {
		_, err = l.D.RedispatchFeature(ctx, id.Feature, reason)
	} else {
		_, err = l.D.Redispatch(ctx, id, reason)
	}
	return err
}

// Reap removes a done ticket's or feature's terminals, tabs, worktree and branch.
func (l Live) Reap(ctx context.Context, id ticket.ID) (string, error) {
	res, err := l.D.Reap(ctx, id, false)
	var parts []string
	if len(res.Terminals) > 0 {
		parts = append(parts, "terminals "+strings.Join(res.Terminals, " "))
	}
	if len(res.Tabs) > 0 {
		parts = append(parts, "tabs "+strings.Join(res.Tabs, " "))
	}
	if res.Worktree != "" {
		parts = append(parts, "worktree "+filepath.Base(res.Worktree))
	}
	if res.Branch != "" {
		parts = append(parts, "branch "+res.Branch)
	}
	return strings.Join(parts, ", "), err
}

// Fail moves an in-progress ticket or feature to failed.
func (l Live) Fail(_ context.Context, id ticket.ID, reason string) error {
	if id.IsFeature() {
		_, _, err := feature.Transition(l.D.Config.Root, feature.Request{
			Serial: id.Feature, From: ticket.InProgress, To: ticket.Failed, Actor: ticket.Rotor, Detail: reason,
		})
		return err
	}
	_, _, err := ticket.Transition(l.D.Config.Root, ticket.Request{
		ID: id, From: ticket.InProgress, To: ticket.Failed, Actor: ticket.Rotor, Detail: reason,
	})
	return err
}

// Outcome is an action a pass took and how it went.
type Outcome struct {
	Action
	Err error
}

// Pass reports one reconcile pass.
type Pass struct {
	At   time.Time
	Took time.Duration
	// Err is set when the pass couldn't observe the project; it then took no actions.
	Err error
	// Done are the actions the pass took.
	Done []Outcome
	// Next are the actions the state after the pass still calls for: what the next pass will do.
	// Waiting are the tickets held back.
	Next    []Action
	Waiting []Wait
}

// Default timings.
const (
	DefaultResync   = 60 * time.Second
	DefaultDebounce = 250 * time.Millisecond
)

// Reconciler runs passes for one project. Use one per board, from one goroutine.
type Reconciler struct {
	Config  config.Config
	Core    hc.API
	Git     Worktrees
	Effects Effects
	// Grader and Reviews are the grade and review hooks; nil leaves those steps out.
	Grader  Grader
	Reviews ReviewWatcher
	// Answers delivers waiting answers; nil leaves that step out.
	Answers AnswerRelay
	// Escalations tells mgmt about failures and finished features; nil leaves that step out.
	Escalations EscalationRelay

	// Now is the clock (default time.Now).
	Now func() time.Time
	// Resync is how often a pass runs with no event to prompt it (default DefaultResync).
	Resync time.Duration
	// Debounce is how long Run lets triggers settle before a pass (default DefaultDebounce).
	Debounce time.Duration

	mu      sync.Mutex
	backoff map[ticket.ID]failure
}

type failure struct {
	n     int
	until time.Time
}

// Backoff after a failed action: 30s, doubling per failure up to 10m.
const (
	backoffBase = 30 * time.Second
	backoffMax  = 10 * time.Minute
)

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Observe reads the project into a State.
func (r *Reconciler) Observe(ctx context.Context) (State, error) {
	root := r.Config.Root
	store, err := feature.Load(root)
	if err != nil {
		return State{}, err
	}
	evs, err := events.Read(root)
	if err != nil {
		// Without the log, redispatches can't be counted: better to wait than to redispatch again.
		return State{}, err
	}
	wts, err := r.Git.Worktrees(ctx, root)
	if err != nil {
		return State{}, err
	}
	for i, p := range wts {
		wts[i] = filepath.Clean(p)
	}
	s := State{
		Config: r.Config, Tickets: store.Tickets.Tickets, Features: store.Features, Worktrees: wts, Redispatches: Redispatches(evs),
		Now: r.now(), Grading: r.Grader != nil, Reviewing: r.Reviews != nil, Backoff: map[ticket.ID]time.Time{},
	}
	s.Graded = graded(root, store.Features, evs)
	s.Terminals, s.CoreErr = r.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: r.Config.Project,
	}})
	r.mu.Lock()
	for id, f := range r.backoff {
		s.Backoff[id] = f.until
	}
	r.mu.Unlock()
	return s, nil
}

// graded finds the tickets of grading features whose verdict this round is collected. A record
// that can't be read counts as not graded: the grading step then reports it.
func graded(root string, features []*feature.Feature, evs []events.Event) map[ticket.ID]bool {
	out := map[ticket.ID]bool{}
	for _, f := range features {
		if f.Status != ticket.Grading {
			continue
		}
		round := grade.RoundOf(evs, ticket.FeatureID(f.Serial))
		for _, t := range f.Tickets {
			if ok, _ := grade.Graded(root, t.ID, round); ok {
				out[t.ID] = true
			}
		}
	}
	return out
}

// Pass runs one pass: observe, plan, act, and observe again to report what's next.
func (r *Reconciler) Pass(ctx context.Context) Pass {
	p := Pass{At: r.now()}
	defer func() { p.Took = r.now().Sub(p.At) }()
	s, err := r.Observe(ctx)
	if err != nil {
		p.Err = err
		return p
	}
	if s.CoreErr != nil {
		p.Err = fmt.Errorf("core: %w", s.CoreErr)
		return p
	}
	for _, a := range Plan(s) {
		if ctx.Err() != nil {
			break
		}
		err := r.execute(ctx, a)
		p.Done = append(p.Done, Outcome{Action: a, Err: err})
	}
	if r.Answers != nil && ctx.Err() == nil {
		p.Done = append(p.Done, r.Answers.DeliverAnswers(ctx)...)
	}
	if r.Escalations != nil && ctx.Err() == nil {
		p.Done = append(p.Done, r.Escalations.Escalate(ctx)...)
	}
	if s, err = r.Observe(ctx); err != nil {
		p.Err = err
		return p
	}
	d := Decide(s)
	p.Next, p.Waiting = d.Actions, d.Waiting
	return p
}

// execute carries out one action and logs it to the event log with actor rotor. Transitions log
// themselves; other actions are logged here, and a failure is logged and backs the ticket off.
func (r *Reconciler) execute(ctx context.Context, a Action) error {
	var detail string
	var err error
	switch a.Kind {
	case Dispatch:
		err = r.Effects.Dispatch(ctx, a.ID)
	case Redispatch:
		err = r.Effects.Redispatch(ctx, a.ID, a.Reason)
	case Fail:
		err = r.Effects.Fail(ctx, a.ID, "worker died: "+a.Reason)
	case Reap:
		if detail, err = r.Effects.Reap(ctx, a.ID); detail != "" {
			detail = "reap: " + detail
		}
	case Grade:
		if detail, err = r.Grader.Grade(ctx, a.ID); detail != "" {
			detail = "grade: " + detail
		}
	case WatchReview:
		if detail, err = r.Reviews.WatchReview(ctx, a.ID); detail != "" {
			detail = "review: " + detail
		}
	default:
		err = fmt.Errorf("unknown action %q", a.Kind)
	}
	if err != nil {
		detail = fmt.Sprintf("%s failed: %v", a.Kind, err)
	}
	if detail != "" {
		logErr := events.Append(r.Config.Root, events.Event{Ticket: a.ID.String(), Actor: string(ticket.Rotor), Detail: detail})
		err = errors.Join(err, logErr)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.backoff == nil {
		r.backoff = map[ticket.ID]failure{}
	}
	if err == nil {
		delete(r.backoff, a.ID)
		return nil
	}
	f := r.backoff[a.ID]
	f.n++
	f.until = r.now().Add(min(backoffBase<<min(f.n-1, 8), backoffMax))
	r.backoff[a.ID] = f
	return err
}
