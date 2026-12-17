package action

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/role"
)

// GoalShapeTab is the name of the tab a goal's shaping session runs in.
func GoalShapeTab(slug string) string { return "s-goal-" + slug }

// GoalShapeResult says what ShapeGoal did.
type GoalShapeResult struct {
	Goal     string // the goal's slug
	Terminal string // the shaping session's terminal
	Tab      string // its tab in the app, "" headless or when it was already running
	// Focused is set when the session was already running and ShapeGoal only showed it.
	Focused bool
	// Resumed is the recorded session ShapeGoal resumed, "" when it started the command fresh.
	Resumed string
	// Fresh says why a recorded session wasn't resumed ("" when there was none, or it was).
	Fresh string
	// Headless is set when there is no app to show the session in.
	Headless bool
}

func (r GoalShapeResult) String() string {
	var s string
	switch {
	case r.Focused:
		s = "focused goal " + r.Goal + "'s shaping session " + r.Terminal
	case r.Resumed != "":
		s = "resumed goal " + r.Goal + "'s shaping session " + r.Resumed + " as " + r.Terminal
	default:
		s = "started a shaping session for goal " + r.Goal + " as " + r.Terminal
	}
	if r.Tab != "" {
		s += " in tab " + r.Tab
	}
	if r.Fresh != "" {
		s += " (not resumed: " + r.Fresh + ")"
	}
	if r.Headless {
		s += "; no app: attach with hc attach " + r.Terminal
	}
	return s
}

// ShapeGoal opens draft goal slug's shaping session (`rotor goal shape`), as ShapeJob does for a job: the
// planner's agent in the primary repo's main checkout, in tab s-goal-<slug> (GoalShapeTab), labelled
// hc.RoleShaper and hc.LabelGoal, with ROTOR_ROLE=shaper and ROTOR_SHAPING_GOAL=<slug>
// (role.ShapingGoalEnv) instead of the job's ROTOR_SHAPING. A live one is focused; otherwise the
// session recorded under role.GoalShaper(slug) is resumed when its transcript exists, else the
// planner's command starts fresh. s.Config is the primary repo's config: a goal spans the project.
func ShapeGoal(ctx context.Context, s Shape, slug string) (GoalShapeResult, error) {
	res := GoalShapeResult{Goal: slug}
	g, err := goal.Load(s.Data, slug)
	if err != nil {
		return res, err
	}
	if g.Status != goal.Draft {
		return res, fmt.Errorf("goal %s is %s: only a %s goal is shaped", slug, g.Status, goal.Draft)
	}
	labels := map[string]string{hc.LabelProject: s.Config.Project, hc.LabelRole: hc.RoleShaper, hc.LabelGoal: slug}
	ts, err := s.Core.List(ctx, hc.ListParams{All: true, Labels: labels})
	if err != nil {
		return res, err
	}
	for _, t := range ts {
		if t.Live() {
			res.Terminal, res.Focused = t.Address, true
			res.Headless, err = Focus(ctx, s.App, t.Address)
			return res, err
		}
	}
	for _, t := range ts {
		if err := app.CloseTerminalTab(ctx, s.App, s.Core, t.Address, t.Label(app.LabelTab)); err != nil {
			return res, fmt.Errorf("close finished shaping terminal %s: %w", t.Address, err)
		}
	}

	cfg := s.Config
	cfg.Data = s.Data
	prim, err := cfg.ForRepo("")
	if err != nil {
		return res, err
	}
	space, _, err := (&dispatch.Dispatcher{Config: cfg, Core: s.Core, App: s.App}).Space(ctx)
	if err != nil {
		return res, err
	}
	var how ShapeResult
	argv, err := s.argv(role.GoalShaper(slug), &how)
	if err != nil {
		return res, err
	}
	res.Resumed, res.Fresh = how.Resumed, how.Fresh
	env := map[string]string{
		role.Env:            role.Shaper,
		role.ShapingGoalEnv: slug,
		home.JobsEnv:        filepath.Join(s.Data, home.Jobs),
	}
	p := hc.RunParams{
		Argv:   argv,
		Cwd:    prim.Root,
		Labels: maps.Clone(labels),
		Name:   cfg.Project + "-" + GoalShapeTab(slug),
		// Never ROTOR_JOB (a worker's) nor ROTOR_SHAPING (a job's shaping session).
		Env: dispatch.AgentEnv(env),
	}
	t, tab, err := app.OpenTerminalTab(ctx, s.App, s.Core, space, GoalShapeTab(slug), p)
	if err != nil {
		return res, err
	}
	res.Terminal, res.Tab, res.Headless = t.Address, tab.ID, tab.ID == ""
	if len(tab.Terminals) > 0 {
		res.Headless, err = Focus(ctx, s.App, t.Address)
	}
	return res, err
}
