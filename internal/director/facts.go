package director

import (
	"regexp"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/concern"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// LogFacts are the facts of PlanGoal that come from the event log and the jobs (Observe fills the
// rest: spend, measures, head, the tick record and its terminal).
type LogFacts struct {
	Pending       []Trigger
	Resumed       time.Time
	FailStreak    int
	DoneSinceBest int
	// Floor is when DoneSinceBest and SpendSinceBest count from: the best measure's time, or
	// Resumed when later.
	Floor          time.Time
	Warned         bool
	Ready, Created int
	// Ticks is the highest tick number the start notes give (TickStarts).
	Ticks int
}

var raisedByRe = regexp.MustCompile(`^` + regexp.QuoteMeta(concern.RaisedDetail) + ` by (\d{5})`)

// FromLog gathers goal g's LogFacts from the event log evs and the project's jobs: the wake
// triggers since since (a goal job done, failed or sent back from review, a concern one raised),
// when the goal last went active, the fail streak and the jobs done since the best of measures
// (both after it went active), whether the budget warning at this budget.total is logged, its
// ready and tick-created jobs, and its ticks so far.
func FromLog(evs []events.Event, jobs []*job.Job, g *goal.Goal, since time.Time, measures []goal.Point) LogFacts {
	var lf LogFacts
	mine := map[string]bool{}
	for _, f := range jobs {
		if f.Goal != g.Slug {
			continue
		}
		mine[f.ID()] = true
		if f.CreatedBy != "" {
			lf.Created++
		}
		if f.Status == ticket.Ready {
			lf.Ready++
		}
	}
	key := goal.EventKey(g.Slug)
	for _, e := range evs {
		if e.Ticket == key && e.To == string(goal.Active) && e.From != string(goal.Active) {
			lf.Resumed = e.TS
		}
	}
	lf.Floor = lf.Resumed
	if best, ok := Best(measures); ok && best.TS.After(lf.Floor) {
		lf.Floor = best.TS
	}
	warned := WarnDetail(0, g.Budget.Total)
	warned = warned[strings.LastIndex(warned, " of "):]
	for _, e := range evs {
		if e.Ticket == key {
			if strings.HasPrefix(e.Detail, WarnPrefix) && strings.HasSuffix(e.Detail, warned) {
				lf.Warned = true
			}
			continue
		}
		if m := raisedByRe.FindStringSubmatch(e.Detail); m != nil {
			if mine[m[1]] && e.TS.After(since) {
				lf.Pending = append(lf.Pending, Trigger{Kind: JobConcern, Job: m[1], At: e.TS})
			}
			continue
		}
		if !mine[e.Ticket] {
			continue
		}
		var kind TriggerKind
		switch {
		case e.To == string(ticket.Done) && e.From != e.To:
			kind = JobDone
			if e.TS.After(lf.Resumed) {
				lf.FailStreak = 0
			}
			if e.TS.After(lf.Floor) {
				lf.DoneSinceBest++
			}
		case e.To == string(ticket.Failed) && e.From != e.To:
			kind = JobFailed
			if e.TS.After(lf.Resumed) {
				lf.FailStreak++
			}
		case e.From == string(ticket.Review) && e.To == string(ticket.InProgress):
			kind = JobSentBack
		default:
			continue
		}
		if e.TS.After(since) {
			lf.Pending = append(lf.Pending, Trigger{Kind: kind, Job: e.Ticket, At: e.TS})
		}
	}
	lf.Ticks = TickStarts(evs, g.Slug)
	return lf
}
