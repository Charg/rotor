package director

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ticket"
)

// TickLogPath is tick n's log record: state/director/<slug>/ticks/<NNNN>.json.
func TickLogPath(data, slug string, n int) string {
	return filepath.Join(data, goal.StateDir, slug, "ticks", fmt.Sprintf("%04d.json", n))
}

// TickLog is a collected tick, kept for the board's timeline and for the director's next ticks.
type TickLog struct {
	N        int       `json:"n"`
	Retry    bool      `json:"retry,omitempty"`
	State    TickState `json:"state"`
	Triggers []Trigger `json:"triggers"`
	Session  string    `json:"session,omitempty"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended"`
	// Cost is the session's dollars; CostErr why it couldn't be read.
	Cost       float64 `json:"cost"`
	CostErr    string  `json:"cost_err,omitempty"`
	Summary    string  `json:"summary,omitempty"`
	Phase      string  `json:"phase,omitempty"`
	Idle       string  `json:"idle,omitempty"`
	Checkpoint string  `json:"checkpoint,omitempty"`
	Actions    []Did   `json:"actions,omitempty"`
	// Unreported are commands the log has for the tick that its result doesn't list.
	Unreported []Logged `json:"unreported,omitempty"`
	// Notes are the steering notes the tick acknowledged, with what it did about each.
	Notes []NoteAck `json:"notes,omitempty"`
	// MeasureBefore is the last usable measure point when it started, MeasureAfter when it ended.
	MeasureBefore *goal.Point `json:"measure_before,omitempty"`
	MeasureAfter  *goal.Point `json:"measure_after,omitempty"`
	// Problem is why the tick is unusable (failed) or refused.
	Problem string `json:"problem,omitempty"`
}

// Collect reads goal slug's ended tick (TickRecord.Last says TickEnded; any other is left alone)
// and closes it. With no result from an agent that went idle or exited, limit.Interrupted
// rules first: a turn that raised the account hold itself is left as it is (the record takes that
// turn, so the tick runs on, and limit's resumeAgents tells it to carry on once the hold lifts); a
// tick whose turn didn't but that another agent's hold stops retrying is left uncollected, for a
// pass after the hold lifts to judge (it is in limit.State.Interrupted only in the first case); and a
// session the hold bricked is refused (TickRefused: PlanGoal ticks again with the same triggers,
// no retry spent). Otherwise the result is judged (ParseResult, against LoggedOf): usable is
// TickDone, its acknowledged notes counted seen and a checkpoint it names holding the goal
// (goal.HoldCheckpoint); unusable is TickFailed with its problem (PlanGoal's retry, then
// HoldTickFailed). Then it writes the tick's log (TickLogPath), the record's state, and closes the
// terminal, returning the line the caller logs on the goal's event key.
func (t Ticker) Collect(ctx context.Context, slug string) (string, error) {
	data := t.data()
	rec, ok, err := ReadTick(data, slug)
	if err != nil || !ok || rec.State != "" {
		return "", err
	}
	term, found, err := t.terminal(ctx, slug, rec.Terminal)
	if err != nil {
		return "", err
	}
	now := t.now().UTC()
	if rec.Last(term, found, now).State != TickEnded {
		return "", nil
	}
	out, err := os.ReadFile(ResultPath(data, slug, rec.N))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if strings.TrimSpace(string(out)) == "" && rec.Terminal != "" {
		idle := found && term.Live() && term.LiveState().Phase == hc.PhaseIdle
		retries := 0
		if rec.Retry {
			retries = 1
		}
		a := limit.Agent{Terminal: rec.Terminal, Role: hc.RoleDirector, Subject: slug, Session: rec.Session, Turn: term.Turn}
		wait, bricked, err := limit.Interrupted(data, a, idle, retries, limit.BackoffFor(t.D.Config), now)
		if err != nil {
			return "", err
		}
		if wait && idle {
			// Only a tick whose own turn raised the hold is told to carry on when it lifts
			// (resumeAgents tells limit.State.Interrupted). Another agent's hold only stops its
			// retry: it is left as it is, and a pass after the hold lifts collects it.
			s, err := limit.Read(data)
			if err != nil {
				return "", err
			}
			if !slices.ContainsFunc(s.Interrupted, func(a limit.Agent) bool { return a.Terminal == rec.Terminal }) {
				return "", nil
			}
			rec.Turn = term.Turn
			if err := writeJSON(TickPath(data, slug), rec); err != nil {
				return "", err
			}
			return fmt.Sprintf("tick %d stopped on the account hold: it carries on once the hold lifts", rec.N), nil
		}
		if wait || bricked {
			return t.finish(ctx, slug, rec, TickRefused, "refused by the account hold", Result{}, Check{}, now)
		}
	}
	evs, err := events.Read(data)
	if err != nil {
		return "", err
	}
	r, c, problem := ParseResult(out, rec.Notes, LoggedOf(evs, slug, rec.N))
	state := TickDone
	if problem != "" {
		state = TickFailed
	}
	return t.finish(ctx, slug, rec, state, problem, r, c, now)
}

// finish records rec's tick as state: its log, then its record, a checkpoint's hold, and its
// terminal closed.
func (t Ticker) finish(ctx context.Context, slug string, rec TickRecord, state TickState, problem string, r Result, c Check, now time.Time) (string, error) {
	data := t.data()
	log := TickLog{N: rec.N, Retry: rec.Retry, State: state, Triggers: rec.Triggers, Session: rec.Session, Started: rec.Started,
		Ended: now, Problem: problem}
	if state == TickDone {
		log.Summary, log.Phase, log.Idle, log.Checkpoint, log.Actions, log.Notes = r.Summary, r.Phase, r.Idle, r.Checkpoint, r.Actions, r.Notes
		log.Unreported = c.Unreported
	}
	if rec.Session != "" {
		if d, err := t.cost(rec.Session); err != nil {
			log.CostErr = err.Error()
		} else {
			log.Cost = d
		}
	}
	measures, err := goal.Measures(data, slug)
	if err != nil {
		return "", err
	}
	log.MeasureBefore, log.MeasureAfter = lastUsable(measures, rec.Started), lastUsable(measures, now)
	if err := writeJSON(TickLogPath(data, slug, rec.N), log); err != nil {
		return "", err
	}

	rec.State, rec.Ended, rec.Problem = state, now, problem
	if state == TickDone {
		for _, id := range rec.Notes {
			if n, err := strconv.Atoi(strings.TrimPrefix(id, "n")); err == nil && n > rec.NotesSeen {
				rec.NotesSeen = n
			}
		}
	}
	if err := writeJSON(TickPath(data, slug), rec); err != nil {
		return "", err
	}
	var errs []error
	if state == TickDone && strings.TrimSpace(r.Checkpoint) != "" {
		errs = append(errs, checkpoint(data, slug, strings.TrimSpace(r.Checkpoint)))
	}
	if rec.Terminal != "" {
		errs = append(errs, app.CloseTerminalTab(ctx, t.D.App, t.D.Core, rec.Terminal, rec.Tab))
	}
	return tickDetail(log), errors.Join(errs...)
}

// checkpoint holds active goal slug at the checkpoint its tick reached.
func checkpoint(data, slug, name string) error {
	g, err := goal.Load(data, slug)
	if err != nil || g.Status != goal.Active {
		return err
	}
	_, _, err = goal.Transition(data, goal.Request{Slug: slug, From: goal.Active, To: goal.Held, Actor: ticket.Rotor,
		Hold: goal.HoldCheckpoint, Detail: "checkpoint: " + name})
	return err
}

// tickDetail is a collected tick's line on its goal's event key.
func tickDetail(l TickLog) string {
	switch l.State {
	case TickDone:
		s := fmt.Sprintf("tick %d done: %s", l.N, firstLine(l.Summary))
		if n := len(l.Unreported); n > 0 {
			s += fmt.Sprintf(" (%d action(s) not in its result)", n)
		}
		return s
	case TickRefused:
		return fmt.Sprintf("tick %d refused by the account hold: it ticks again once the hold lifts", l.N)
	}
	return fmt.Sprintf("tick %d unusable: %s", l.N, l.Problem)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// lastUsable is the last measure point of ps without Err taken at or before at.
func lastUsable(ps []goal.Point, at time.Time) *goal.Point {
	var last *goal.Point
	for i := range ps {
		if ps[i].Err == "" && !ps[i].TS.After(at) {
			last = &ps[i]
		}
	}
	return last
}

// terminal finds goal slug's director terminal addr among the core's, found false when it is gone.
func (t Ticker) terminal(ctx context.Context, slug, addr string) (hc.Terminal, bool, error) {
	if addr == "" {
		return hc.Terminal{}, false, nil
	}
	ts, err := t.D.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: t.D.Config.Project, hc.LabelRole: hc.RoleDirector, hc.LabelGoal: slug,
	}})
	if err != nil {
		return hc.Terminal{}, false, err
	}
	for _, term := range ts {
		if term.Address == addr {
			return term, true, nil
		}
	}
	return hc.Terminal{}, false, nil
}

// cost is session id's dollars: Ticker.Cost, or its Claude Code transcript's (internal/cost).
func (t Ticker) cost(id string) (float64, error) {
	if t.Cost != nil {
		return t.Cost(id)
	}
	path, err := cost.Find(id)
	if err != nil {
		return 0, err
	}
	s, err := cost.Summarize(path)
	return s.Dollars.Total, err
}
