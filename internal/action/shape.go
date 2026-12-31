package action

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/ticket"
)

// Shape is what ShapeJob opens a draft job's shaping session with.
type Shape struct {
	// Config is the job's repo's config (cfg.ForRepo(f.Repo)). The session runs with its planner
	// agent in the primary repo's main checkout (Config.ForRepo("")), where rotor init installs the
	// SessionStart hook, the skills and the data directory's access entry; in a project of several
	// repos its context names the job's repo and checkout when that isn't the primary.
	Config config.Config
	// App is the desktop app, or nil to run headless.
	App  app.App
	Core hc.API
	// Data is the project's data directory.
	Data string
	// Transcript finds a Claude Code session's transcript (cost.Find, the default when nil),
	// wrapping cost.ErrNoTranscript when it is gone.
	Transcript func(id string) (string, error)
	// Proposal, when not 0, is the number of the open proposal a done spike's triage session
	// starts with (`rotor job shape --proposal P<n>`): its env's role.ShapingProposalEnv. Only a
	// triage session takes one.
	Proposal int
}

// ShapeResult says what ShapeJob did.
type ShapeResult struct {
	Job      string // the job's serial, NNNNN
	Terminal string // the shaping session's terminal
	Tab      string // its tab in the app, "" headless or when it was already running
	// Focused is set when the session was already running and ShapeJob only showed it.
	Focused bool
	// Resumed is the recorded session ShapeJob resumed, "" when it started the command fresh.
	Resumed string
	// Fresh says why a recorded session wasn't resumed ("" when there was none, or it was).
	Fresh string
	// Headless is set when there is no app to show the session in: attach to Terminal instead
	// (AttachCommand).
	Headless bool
}

func (r ShapeResult) String() string {
	var s string
	switch {
	case r.Focused:
		s = "focused job " + r.Job + "'s shaping session " + r.Terminal
	case r.Resumed != "":
		s = "resumed job " + r.Job + "'s shaping session " + r.Resumed + " as " + r.Terminal
	default:
		s = "started a shaping session for job " + r.Job + " as " + r.Terminal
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

// Shapeable says why job f can't have a shaping session, or nil when it can: a draft is shaped,
// and a done spike (a kind that delivers a report) with open proposals gets a triage session
// (Triage); never the concern inbox. The board offers B exactly when it is nil.
func Shapeable(f *job.Job) error { return ShapeableWith(f, OpenProposals(f)) }

// ShapeableWith is Shapeable with f's open proposals already read (the board's Files), so it
// reads no files.
func ShapeableWith(f *job.Job, open []*proposal.Proposal) error {
	if job.IsInbox(f) {
		return fmt.Errorf("job %s is the concern inbox: it is never shaped", f.ID())
	}
	if Triage(f) {
		if len(open) == 0 {
			return fmt.Errorf("job %s is a done %s with no open proposals: there is nothing to triage", f.ID(), f.Playbook().Kind)
		}
		return nil
	}
	if f.Status != ticket.Draft {
		return fmt.Errorf("job %s is %s: only a %s job is shaped, or a done spike with open proposals triaged", f.ID(), f.Status, ticket.Draft)
	}
	return nil
}

// Triage reports whether job f's shaping session would triage its proposals rather than shape
// it: f is a done job whose kind delivers a report (a spike). Shapeable says whether it has any
// open proposals to triage.
func Triage(f *job.Job) bool {
	return f.Status == ticket.Done && f.Playbook().Deliverable == job.DeliverReport
}

// ShapeTab is the name of the tab a job's shaping session runs in.
func ShapeTab(serial string) string { return "s-" + serial }

// ShapeJob opens draft job serial's shaping session (`rotor job shape`, board key B): the
// planner's agent, told by its SessionStart hook (`rotor role session`) which job it shapes, in a
// tab of its own in the primary repo's main checkout (told the job's repo and its checkout when the
// job is another repo's). A done spike with open proposals gets the same session to triage them
// (Triage; its session start says so), told the proposal to start with when s.Proposal is set. A
// live shaping session of the job is focused.
// Otherwise the session recorded in state/shapers/<NNNNN>.json is resumed with the planner's
// resume command when its transcript still exists, or the planner's command starts fresh; the
// job's finished shaping terminals are closed first. Only a Shapeable job is shaped.
func ShapeJob(ctx context.Context, s Shape, serial int) (ShapeResult, error) {
	f, err := job.Find(s.Data, serial)
	if err != nil {
		return ShapeResult{}, err
	}
	res := ShapeResult{Job: f.ID()}
	if err := Shapeable(f); err != nil {
		return res, err
	}
	if s.Proposal != 0 {
		if !Triage(f) {
			return res, fmt.Errorf("job %s is %s: --proposal is only for a done spike's triage session", f.ID(), f.Status)
		}
		if p := proposal.Find(OpenProposals(f), s.Proposal); p == nil {
			return res, fmt.Errorf("spike %s has no open proposal %s", f.ID(), proposal.Ref(s.Proposal))
		}
	}
	labels := map[string]string{hc.LabelProject: s.Config.Project, hc.LabelRole: hc.RoleShaper}
	ts, err := hc.ListJob(ctx, s.Core, hc.ListParams{All: true, Labels: labels}, f.ID())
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
	argv, err := s.argv(f.ID(), &res)
	if err != nil {
		return res, err
	}
	env := map[string]string{
		role.Env:        role.Shaper,
		role.ShapingEnv: f.ID(),
		home.JobsEnv:    filepath.Join(s.Data, home.Jobs),
	}
	if !config.SamePath(cfg.Root, prim.Root) {
		env[role.ShapingRepoEnv], env[role.ShapingCheckoutEnv] = cfg.Repo, cfg.Root
	}
	if s.Proposal != 0 {
		env[role.ShapingProposalEnv] = proposal.Ref(s.Proposal)
	}
	p := hc.RunParams{
		Argv:   argv,
		Cwd:    prim.Root,
		Labels: maps.Clone(labels),
		Name:   cfg.Project + "-s-" + f.ID(),
		// Never ROTOR_JOB, which marks a worker, nor ROTOR_ROLE=planner, whose record the
		// session would take over.
		Env: dispatch.AgentEnv(env),
	}
	p.Labels[hc.LabelJob] = f.ID()
	t, tab, err := app.OpenTerminalTab(ctx, s.App, s.Core, space, ShapeTab(f.ID()), p)
	if err != nil {
		return res, err
	}
	res.Terminal, res.Tab, res.Headless = t.Address, tab.ID, tab.ID == ""
	if len(tab.Terminals) > 0 {
		res.Headless, err = Focus(ctx, s.App, t.Address)
	}
	return res, err
}

// argv is the shaping session's command for job: the recorded session resumed, else the planner's
// command, a config.SessionPlaceholder in it a fresh id.
func (s Shape) argv(serial string, res *ShapeResult) ([]string, error) {
	fresh, _ := dispatch.ExpandSession(s.Config.Planner.Command)
	if len(fresh) == 0 {
		return nil, errors.New("the planner has no command")
	}
	rec, err := role.LoadShaper(s.Data, serial)
	if err != nil {
		res.Fresh = "can't read its session record: " + err.Error()
		return fresh, nil
	}
	if rec.Session == "" {
		return fresh, nil
	}
	transcript := s.Transcript
	if transcript == nil {
		transcript = cost.Find
	}
	argv, err := dispatch.ResumeArgv(s.Config.Planner, rec.Session, transcript)
	switch {
	case errors.Is(err, dispatch.ErrNoResume):
		res.Fresh = "session " + rec.Session + ": planner.resume isn't set"
	case errors.Is(err, cost.ErrNoTranscript):
		res.Fresh = "session " + rec.Session + ": its transcript is gone"
	case err != nil:
		res.Fresh = "session " + rec.Session + ": " + err.Error()
	default:
		res.Resumed = rec.Session
		return argv, nil
	}
	return fresh, nil
}
