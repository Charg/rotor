package escalate

import (
	"fmt"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
)

// Goal escalations (DetectGoals). A goal's hold is GoalHold(hold): goal-budget, goal-regressed, ...
const (
	// GoalBudgetWarn: a goal's spend crossed budget.warn (director.WarnDetail).
	GoalBudgetWarn Event = "goal-budget-warn"
	// GoalConfirm: a goal's director says done_when holds; a person accepts it.
	GoalConfirm Event = "goal-confirm"
	// GoalMeasureBroken: a goal's measure gave no number twice at one head.
	GoalMeasureBroken Event = "goal-measure-broken"
)

// GoalHold is the escalation of a goal held with hold h: goal-<hold>.
func GoalHold(h goal.Hold) Event { return Event("goal-" + string(h)) }

// isGoal reports whether ev is a goal escalation, whose Subject is the goal's slug.
func isGoal(ev Event) bool { return strings.HasPrefix(string(ev), "goal-") }

// DetectGoals returns the goal escalations goals, the event log and each goal's measure history
// (by slug) call for:
//
//   - goal-<hold>, for each goal held with a hold other than paused (a person's or mgmt's own
//     act), keyed by its last move to held; its reason is the hold event's detail after the hold;
//   - goal-budget-warn, for each goal not done or abandoned with a budget warning logged,
//     keyed by the last one (director.WarnDetail, once per budget.total);
//   - goal-confirm, for each goal in confirm, keyed by its last move to confirm;
//   - goal-measure-broken, for each goal not done or abandoned whose last two measure points
//     both have Err at one head, keyed by the second.
//
// A goal that leaves the state drops its pending escalation (Relay.Run); a key never repeats, so a
// restart doesn't either. It is pure.
func DetectGoals(goals []*goal.Goal, evs []events.Event, measures map[string][]goal.Point) []Escalation {
	held := map[string]events.Event{}
	confirm := map[string]time.Time{}
	warn := map[string]events.Event{}
	for _, e := range evs {
		slug, ok := strings.CutPrefix(e.Ticket, goal.EventKey(""))
		if !ok {
			continue
		}
		switch {
		case e.To == string(goal.Held):
			held[slug] = e
		case e.To == string(goal.Confirm):
			confirm[slug] = e.TS
		case e.To == "" && strings.HasPrefix(e.Detail, director.WarnPrefix):
			warn[slug] = e
		}
	}
	var out []Escalation
	for _, g := range goals {
		s := g.Slug
		switch {
		case g.Status == goal.Held && g.Hold != goal.HoldPaused && g.Hold != "":
			ev := GoalHold(g.Hold)
			e := held[s]
			out = append(out, Escalation{Key: key(ev, s, e.TS), Event: ev, Subject: s, Reason: holdReason(e.Detail, g.Hold)})
		case g.Status == goal.Confirm:
			out = append(out, Escalation{Key: key(GoalConfirm, s, confirm[s]), Event: GoalConfirm, Subject: s})
		}
		if g.Status.Final() {
			continue
		}
		if e, ok := warn[s]; ok {
			out = append(out, Escalation{Key: key(GoalBudgetWarn, s, e.TS), Event: GoalBudgetWarn, Subject: s,
				Reason: strings.TrimSpace(strings.TrimPrefix(e.Detail, director.WarnPrefix))})
		}
		if ps := measures[s]; len(ps) >= 2 {
			a, b := ps[len(ps)-2], ps[len(ps)-1]
			if a.Err != "" && b.Err != "" && a.Head == b.Head {
				out = append(out, Escalation{Key: key(GoalMeasureBroken, s, b.TS), Event: GoalMeasureBroken, Subject: s,
					Reason: fmt.Sprintf("no number twice at %s: %s", shortHead(b.Head), b.Err)})
			}
		}
	}
	return out
}

// holdReason is a hold event's detail without its "hold: <hold>" part.
func holdReason(detail string, h goal.Hold) string {
	rest := strings.TrimPrefix(detail, "hold: "+string(h))
	return strings.TrimSpace(strings.TrimPrefix(rest, ";"))
}

func shortHead(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}
