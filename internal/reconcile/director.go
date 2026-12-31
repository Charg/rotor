package reconcile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Goal director actions (director.PlanGoal's, as Kinds of an Action whose Goal is set).
const (
	// Tick starts a goal director's tick: an agent, which a pause or the account hold holds back.
	Tick = Kind(director.Tick)
	// CollectTick reads an ended tick's result, writes its record and closes its terminal.
	CollectTick = Kind(director.Collect)
	// Measure starts a goal's measure after a merge moved the head.
	Measure = Kind(director.Measure)
	// GoalHold moves an active goal to held for a stop trigger or a twice-failed tick.
	GoalHold = Kind(director.Hold)
	// GoalWarn logs a goal's budget warning once.
	GoalWarn = Kind(director.Warn)
)

// WaitTick is a goal's tick held back by its debounce (quiet after the latest trigger, gap after
// the last tick); its Until is when it may start.
const WaitTick WaitKind = "tick"

// WaitGoalFacts is a goal rotor can't plan: its facts couldn't be read (State.DirectorErr, no
// action at all), or its spend couldn't (GoalFacts.SpendErr: no tick, since the budget and stall
// triggers can't be judged). Its Reason says which.
const WaitGoalFacts WaitKind = "goal-facts"

// Director takes a goal director's steps (director.Ticker and director.Measurer do them): start a
// tick, collect an ended one, start a measure. Each returns a detail for the goal's event log, ""
// when there is nothing worth logging.
type Director interface {
	Tick(ctx context.Context, a director.Action) (string, error)
	Collect(ctx context.Context, slug string) (string, error)
	Measure(ctx context.Context, slug string) (string, error)
}

// directorFacts gathers director.Facts for every goal a pass may act on: each active goal, and any
// goal whose last tick hasn't been collected. A goal whose facts can't be read is left out with an
// error in errs: it never fails the pass.
func (r *Reconciler) directorFacts(ctx context.Context, s *State, goals []*goal.Goal, jobs []*job.Job, evs []events.Event) {
	shares := goal.Shares(r.Config.MaxWorkers, s.Goals.Weight)
	heads := map[string]string{}
	for _, g := range goals {
		if g.Status == goal.Draft {
			continue
		}
		f, skip, err := r.goalFacts(ctx, s, g, jobs, evs, heads)
		if skip {
			continue
		}
		if err != nil {
			if s.DirectorErr == nil {
				s.DirectorErr = map[string]string{}
			}
			s.DirectorErr[g.Slug] = err.Error()
			continue
		}
		f.Share = shares[g.Slug]
		s.Directors = append(s.Directors, f)
	}
}

// goalFacts gathers goal g's director.Facts. heads caches each measure repo's head by its root. skip
// says g is a goal a pass doesn't act on (not active, with no tick to collect), read no further.
func (r *Reconciler) goalFacts(ctx context.Context, s *State, g *goal.Goal, jobs []*job.Job, evs []events.Event, heads map[string]string) (_ director.Facts, skip bool, err error) {
	data := r.data()
	f := director.Facts{Slug: g.Slug, Goal: g.Frontmatter, Now: s.Now, Quiet: r.Config.Director.Quiet, Gap: r.Config.Director.Gap}
	rec, ok, err := director.ReadTick(data, g.Slug)
	if err != nil {
		return f, false, err
	}
	if ok {
		term, found := terminalAt(s.Terminals, rec.Terminal)
		f.Last = rec.Last(term, found, s.Now)
	}
	if g.Status != goal.Active && f.Last.State != director.TickRunning && f.Last.State != director.TickEnded {
		return f, true, nil
	}
	if f.Measures, err = goal.Measures(data, g.Slug); err != nil {
		return f, false, err
	}
	lf := director.FromLog(evs, jobs, g, f.Last.Since, f.Measures)
	f.Pending, f.Resumed, f.FailStreak, f.DoneSinceBest = lf.Pending, lf.Resumed, lf.FailStreak, lf.DoneSinceBest
	f.Warned, f.Ready, f.Created = lf.Warned, lf.Ready, lf.Created
	if g.Status != goal.Active {
		return f, false, nil
	}
	if sp, ok := s.Goals.Spend[g.Slug]; ok {
		f.Spend = sp.Dollars()
	}
	if g.Measure != nil {
		f.SpendSinceBest = r.spendSince(g, jobs, evs, lf.Floor)
		f.Measuring = goalMeasuring(data, s, g.Slug)
		if rc, err := r.Config.ForRepo(g.Repo); err == nil {
			h, ok := heads[rc.Root]
			if !ok {
				if base := repoBase(ctx, r.Git, rc.Root); base != "" {
					h, _ = r.Git.Rev(ctx, rc.Root, base)
				}
				heads[rc.Root] = h
			}
			f.Head = h
		}
	}
	return f, false, nil
}

// spendSince is what goal g's sessions started after floor have spent (cost.GoalSpend over the
// events after it, through the Reconciler's cache): the stall trigger's dollars since the best
// measure. Spend that can't be read counts as none.
func (r *Reconciler) spendSince(g *goal.Goal, jobs []*job.Job, evs []events.Event, floor time.Time) float64 {
	r.mu.Lock()
	cache := r.spend
	r.mu.Unlock()
	if cache == nil {
		return 0
	}
	var after []events.Event
	for _, e := range evs {
		if e.TS.After(floor) {
			after = append(after, e)
		}
	}
	sp, err := cost.GoalSpend(after, cost.Goal{Slug: g.Slug, Jobs: job.GoalSerials(jobs, g.Slug)}, cache)
	if err != nil {
		return 0
	}
	return sp.Dollars()
}

// goalMeasuring reports whether goal slug's measure is live (a measurer terminal) or starting (a
// record with no terminal yet, for less than director.StartingFor).
func goalMeasuring(data string, s *State, slug string) bool {
	if measuring(s.Terminals, slug) {
		return true
	}
	rec, ok, err := director.ReadRecord(data, slug)
	return err == nil && ok && rec.Finished == nil && rec.Terminal == "" && s.Now.Sub(rec.Started) < director.StartingFor
}

// terminalAt finds the terminal at addr among terms.
func terminalAt(terms []hc.Terminal, addr string) (hc.Terminal, bool) {
	if addr == "" {
		return hc.Terminal{}, false
	}
	for _, t := range terms {
		if t.Address == addr {
			return t, true
		}
	}
	return hc.Terminal{}, false
}

// planGoals adds each goal's director.PlanGoal to d: a hold or warning always; ticks, collections
// and measures only with a Director (State.Directing). A tick that a pause or the account hold keeps
// back waits as WaitPaused or WaitLimited, one its debounce keeps back as WaitTick; a goal action
// whose last try failed waits out its backoff. A goal whose facts or spend couldn't be read waits
// as WaitGoalFacts: one with no facts plans nothing, one with unknown spend no tick.
func (s State) planGoals(d *Decision, limited bool) {
	for _, slug := range slices.Sorted(maps.Keys(s.DirectorErr)) {
		d.Goals = append(d.Goals, Wait{Kind: WaitGoalFacts, Goal: slug, Reason: "can't read the goal: " + s.DirectorErr[slug]})
	}
	for _, f := range s.Directors {
		f.Paused = s.Paused || limited
		gd := director.PlanGoal(f)
		spendErr := s.Goals.SpendErr[f.Slug]
		for _, a := range gd.Actions {
			if a.Kind != director.Hold && a.Kind != director.Warn && !s.Directing {
				continue
			}
			if a.Kind == director.Tick && spendErr != "" {
				d.Goals = append(d.Goals, Wait{Kind: WaitGoalFacts, Goal: a.Goal, Reason: "spend unknown, no tick: " + spendErr})
				continue
			}
			if until, ok := s.GoalBackoff[a.Goal]; ok && s.Now.Before(until) && a.Kind != director.Hold && a.Kind != director.Warn {
				d.Goals = append(d.Goals, Wait{Kind: WaitBackoff, Goal: a.Goal, Until: until,
					Reason: fmt.Sprintf("%s failed; retrying at %s", a.Kind, until.Format(time.TimeOnly))})
				continue
			}
			d.Actions = append(d.Actions, Action{Kind: Kind(a.Kind), Goal: a.Goal, Director: &a, Reason: a.Reason})
		}
		if !s.Directing {
			continue
		}
		for _, w := range gd.Waiting {
			gw := Wait{Kind: WaitTick, Goal: w.Goal, Until: w.Until, Reason: w.Reason}
			switch {
			case w.Paused && s.Paused:
				gw.Kind, gw.Reason = WaitPaused, "paused: a tick would start an agent"
			case w.Paused:
				gw.Kind, gw.Until = WaitLimited, s.Limit.Lifts
				gw.Reason = "limited: a tick would start an agent; " + s.Limit.What() + ", " + s.Limit.Until()
			}
			d.Goals = append(d.Goals, gw)
		}
	}
}

// executeGoal carries out a goal action and logs it on the goal's event key (goal.EventKey) with
// actor rotor; a hold logs itself through goal.Transition. A failed tick, collection or measure
// backs the goal off.
func (r *Reconciler) executeGoal(ctx context.Context, a Action) error {
	data := r.data()
	slug := a.Goal
	var detail string
	var err error
	switch a.Kind {
	case GoalHold:
		_, _, err = goal.Transition(data, goal.Request{
			Slug: slug, From: goal.Active, To: goal.Held, Actor: ticket.Rotor, Hold: a.Director.Hold, Detail: a.Reason,
		})
		return err
	case GoalWarn:
		return events.Append(data, events.Event{Ticket: goal.EventKey(slug), Actor: string(ticket.Rotor), Detail: a.Reason})
	case Tick:
		detail, err = r.Director.Tick(ctx, *a.Director)
	case CollectTick:
		detail, err = r.Director.Collect(ctx, slug)
	case Measure:
		detail, err = r.Director.Measure(ctx, slug)
	default:
		return fmt.Errorf("unknown goal action %q", a.Kind)
	}
	if err != nil {
		detail = fmt.Sprintf("%s failed: %v", a.Kind, err)
	}
	if detail != "" {
		err = errors.Join(err, events.Append(data, events.Event{Ticket: goal.EventKey(slug), Actor: string(ticket.Rotor), Detail: detail}))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.goalBackoff == nil {
		r.goalBackoff = map[string]failure{}
	}
	if err == nil {
		delete(r.goalBackoff, slug)
		return nil
	}
	f := r.goalBackoff[slug]
	f.n++
	f.until = r.now().Add(min(backoffBase<<min(f.n-1, 8), backoffMax))
	r.goalBackoff[slug] = f
	return err
}

// nextGoalWake is the earliest future Until of a pass's goal waits: when a settling tick may start.
// Run arms a timer to it, so a tick needn't wait out the resync.
func nextGoalWake(waits []Wait, now time.Time) (time.Time, bool) {
	var next time.Time
	for _, w := range waits {
		if w.Until.After(now) && (next.IsZero() || w.Until.Before(next)) {
			next = w.Until
		}
	}
	return next, !next.IsZero()
}
