package action

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

// PersonOrMgmt refuses every agent but mgmt: a job's worker ($ROTOR_JOB) and any other role
// ($ROTOR_ROLE: the planner, a shaping session). Pausing a goal is for a person or mgmt. Like
// PersonOnly it is a guard against a mistake, not security.
func PersonOrMgmt(getenv func(string) string, what string) error {
	if getenv(dispatch.EnvJob) != "" {
		return fmt.Errorf("only a person or mgmt may %s: $%s is set, so this is a job's worker", what, dispatch.EnvJob)
	}
	if r := getenv(role.Env); r != "" && r != hc.RoleMgmt {
		return fmt.Errorf("only a person or mgmt may %s: $%s is %s; ask the person or mgmt to run it", what, role.Env, r)
	}
	return nil
}

// NotMgmt refuses mgmt and a job's worker: they never create goals (rotor goal new). A person, the
// planner and a shaping session may.
func NotMgmt(getenv func(string) string, what string) error {
	if getenv(dispatch.EnvJob) != "" {
		return fmt.Errorf("a job's worker may not %s: $%s is set", what, dispatch.EnvJob)
	}
	if getenv(role.Env) == hc.RoleMgmt {
		return fmt.Errorf("mgmt may not %s: goals are written by a person or the planner", what)
	}
	return nil
}

// NewGoal writes draft goal slug's goal.md skeleton (`rotor goal new`). The caller checks NotMgmt.
func NewGoal(data, slug, title string) (*goal.Goal, error) {
	return goal.Create(data, slug, strings.TrimSpace(title))
}

// StartGoal moves draft goal slug to active (`rotor goal start`): from then on the director works it.
// Only a person starts a goal: the caller checks PersonOnly, and the rules allow only a human.
func StartGoal(data string, actor ticket.Actor, slug string) (events.Event, error) {
	_, ev, err := goal.Transition(data, goal.Request{Slug: slug, From: goal.Draft, To: goal.Active, Actor: actor})
	return ev, err
}

// PauseGoal holds active goal slug as paused (`rotor goal pause`), reason going to the event log. Its
// running jobs finish; no more ticks until a person resumes it. The caller checks PersonOrMgmt.
func PauseGoal(data string, actor ticket.Actor, slug, reason string) (events.Event, error) {
	_, ev, err := goal.Transition(data, goal.Request{
		Slug: slug, From: goal.Active, To: goal.Held, Actor: actor, Hold: goal.HoldPaused, Detail: strings.TrimSpace(reason),
	})
	return ev, err
}

// GoalSpend is what goal slug has spent so far: cost.GoalSpend over the sessions the event log
// records for its jobs (those whose goal field names it) and its ticks, running ones included.
func GoalSpend(data, slug string) (cost.Spend, error) {
	evs, err := events.Read(data)
	if err != nil {
		return cost.Spend{}, err
	}
	store, err := job.Load(data)
	if err != nil {
		return cost.Spend{}, err
	}
	return cost.GoalSpend(evs, SpendGoal(slug, store.Jobs), cost.NewSpendCache(cost.ConfigDir(), data))
}

// SpendGoal is goal slug as cost.GoalSpend sums it: the serials of jobs whose goal field names it.
func SpendGoal(slug string, jobs []*job.Job) cost.Goal {
	g := cost.Goal{Slug: slug}
	for _, f := range jobs {
		if f.Goal == slug {
			g.Jobs = append(g.Jobs, f.Serial)
		}
	}
	return g
}

// ResumeGoal moves held goal slug back to active (`rotor goal resume`). A budget hold resumes only once
// budget.total is above the goal's spend (GoalSpend): raise it with SetGoalBudget first. Only a
// person resumes: the caller checks PersonOnly.
func ResumeGoal(data string, actor ticket.Actor, slug string) (events.Event, error) {
	g, err := goal.Load(data, slug)
	if err != nil {
		return events.Event{}, err
	}
	if g.Status == goal.Held && g.Hold == goal.HoldBudget {
		spend, err := GoalSpend(data, slug)
		if err != nil {
			return events.Event{}, err
		}
		if g.Budget.Total <= spend.Dollars() {
			return events.Event{}, fmt.Errorf("goal %s is held for its budget: it has spent %s of %s; raise it with `rotor goal budget %s <dollars>` first",
				slug, Dollars(spend.Dollars()), Dollars(g.Budget.Total), slug)
		}
	}
	_, ev, err := goal.Transition(data, goal.Request{Slug: slug, From: goal.Held, To: goal.Active, Actor: actor})
	return ev, err
}

// SetGoalBudget sets goal slug's budget.total to dollars (`rotor goal budget`), logging the change. Only a
// person changes a budget: the caller checks PersonOnly.
func SetGoalBudget(data string, actor ticket.Actor, slug string, dollars float64) (events.Event, error) {
	if dollars < 0 {
		return events.Event{}, fmt.Errorf("budget %s: want 0 or more dollars", Dollars(dollars))
	}
	g, err := goal.Load(data, slug)
	if err != nil {
		return events.Event{}, err
	}
	detail := "budget: " + Dollars(g.Budget.Total) + " → " + Dollars(dollars)
	_, ev, err := goal.Update(data, slug, actor, detail, func(g *goal.Goal) error {
		g.SetBudgetTotal(dollars)
		return nil
	})
	return ev, err
}

// ParseDollars parses a budget such as "350", "$350" or "120.50".
func ParseDollars(s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(s), "$"), 64)
	if err != nil {
		return 0, fmt.Errorf("invalid budget %q: want dollars, e.g. 350", s)
	}
	return v, nil
}

// Dollars formats an amount as $<n>, with cents only when it has them.
func Dollars(v float64) string {
	if v == float64(int64(v)) {
		return "$" + strconv.FormatInt(int64(v), 10)
	}
	return "$" + strconv.FormatFloat(v, 'f', 2, 64)
}

// NoteGoal appends a steering note to goal slug's steering.md (`rotor goal note`, goal.AppendNote) and
// returns its id. The director's next tick reads it and acknowledges it; a note doesn't wake the
// director by itself.
func NoteGoal(data, slug, text string) (string, error) {
	return goal.AppendNote(data, slug, text, time.Now())
}

// GoalJob is one of a goal's jobs in its status.
type GoalJob struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	CreatedBy string `json:"created_by,omitempty"`
}

// GoalStatus is a goal's read model (`rotor goal status --json`), for the director, the board and a
// person alike. Later jobs fill in what they add (worker share, tick state).
type GoalStatus struct {
	Slug  string           `json:"slug"`
	Title string           `json:"title"`
	Path  string           `json:"path"`
	Goal  goal.Frontmatter `json:"goal"`
	// Jobs are the jobs whose goal field names this goal, by status, in serial order.
	Jobs map[ticket.Status][]GoalJob `json:"jobs"`
	// Spend is what the goal has spent, in dollars (GoalSpend).
	Spend float64 `json:"spend"`
	// Spent is Spend by jobs and ticks, with the sessions no transcript or digest gives.
	Spent cost.Spend `json:"spent"`
	// Measure is the goal's last usable measure point, nil with none.
	Measure *goal.Point `json:"measure,omitempty"`
	// Measures is the goal's measure history, oldest first, err points included.
	Measures []goal.Point `json:"measures,omitempty"`
	// Measuring is the record of a measure run started and not finished (director.Record), nil
	// with none.
	Measuring *director.Record `json:"measuring,omitempty"`
}

// GoalStatusOf reads goal slug's GoalStatus.
func GoalStatusOf(data, slug string) (GoalStatus, error) {
	g, err := goal.Load(data, slug)
	if err != nil {
		return GoalStatus{}, err
	}
	store, err := job.Load(data)
	if err != nil {
		return GoalStatus{}, err
	}
	evs, err := events.Read(data)
	if err != nil {
		return GoalStatus{}, err
	}
	return goalStatus(data, g, store.Jobs, evs, cost.NewSpendCache(cost.ConfigDir(), data))
}

// GoalStatuses reads every goal's GoalStatus (`rotor goal ls`), with the goals that failed to load.
func GoalStatuses(data string) ([]GoalStatus, []ticket.Problem, error) {
	goals, problems, err := goal.List(data)
	if err != nil {
		return nil, nil, err
	}
	store, err := job.Load(data)
	if err != nil {
		return nil, nil, err
	}
	evs, err := events.Read(data)
	if err != nil {
		return nil, nil, err
	}
	cache := cost.NewSpendCache(cost.ConfigDir(), data)
	out := make([]GoalStatus, 0, len(goals))
	for _, g := range goals {
		st, err := goalStatus(data, g, store.Jobs, evs, cache)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, st)
	}
	return out, problems, nil
}

func goalStatus(data string, g *goal.Goal, jobs []*job.Job, evs []events.Event, cache *cost.SpendCache) (GoalStatus, error) {
	st := GoalStatus{Slug: g.Slug, Title: g.Title(), Path: g.Path, Goal: g.Frontmatter, Jobs: map[ticket.Status][]GoalJob{}}
	for _, f := range jobs {
		if f.Goal == g.Slug {
			st.Jobs[f.Status] = append(st.Jobs[f.Status], GoalJob{ID: f.ID(), Slug: f.Slug, Title: f.Title(), CreatedBy: f.CreatedBy})
		}
	}
	spend, err := cost.GoalSpend(evs, SpendGoal(g.Slug, jobs), cache)
	if err != nil {
		return st, err
	}
	st.Spend, st.Spent = spend.Dollars(), spend
	if st.Measures, err = goal.Measures(data, g.Slug); err != nil {
		return st, err
	}
	for i := len(st.Measures) - 1; i >= 0; i-- {
		if st.Measures[i].Err == "" {
			st.Measure = &st.Measures[i]
			break
		}
	}
	rec, ok, err := director.ReadRecord(data, g.Slug)
	if err != nil {
		return st, err
	}
	if ok && rec.Finished == nil {
		st.Measuring = &rec
	}
	return st, nil
}
