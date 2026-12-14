// Package grade grades a submitted job: one grader per ticket, run at once in the job's
// worktree, and acts on their combined verdict (see gradeJob, Combine); or, for a kind that
// grades the whole unit (job.GradeWholeUnit), one grader for the whole job; or, for a kind
// graded by verify alone (job.GradeVerify), one plain terminal running `rotor grade verify`.
//
// Grading takes several reconciler passes, so Grade is one idempotent step. A step starts the
// graders the round lacks, each in a temporary tab and recorded in
// state/graders/<NNNNN>-<NN>.json; once a grader has finished its turn, exited or gone, a later
// step reads its state/verdicts/<NNNNN>-<NN>.json and removes its terminal and tab. A missing or
// invalid verdict gets one more grader, then counts as failed. Once every ticket has a verdict, the
// job moves: satisfied → merging, needs_revision → in-progress with the feedback sent to the
// worker (bounded by max_attempts), failed → failed. A resubmission regrades only the tickets it
// touched (Regrade), behind a run of the verify commands (Grader.gate).
//
// The round is the number of in-progress → grading moves of the job in the event log, so a
// record left by an earlier round (or a board killed mid-step) is recognised as stale and never
// acted on twice.
package grade

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// Grader environment, besides dispatch.SessionEnv blanked out.
const (
	EnvRoot    = dispatch.EnvRoot
	EnvVerdict = "ROTOR_VERDICT"
	// EnvGrading names what a grader judges: a ticket (<NNNNN>/<NN>), or the whole job
	// (<NNNNN>) for a whole-unit grader. rotor concern reads it to record who raised a concern; it
	// gives the grader no other rights.
	EnvGrading = "ROTOR_GRADING"
)

// Busy reports whether a grader terminal is still at it: booting, working, or blocked on a person.
// An idle, errored or exited grader is done with its turn (or will never finish it).
func Busy(term hc.Terminal) bool {
	if !term.Live() {
		return false
	}
	switch term.LiveState().Phase {
	case hc.PhaseBooting, hc.PhaseWorking, hc.PhaseBlocked:
		return true
	}
	return false
}

// Grader grades tickets. It starts graders the way the Dispatcher starts workers: same core, app,
// space, timings and environment scrubbing.
type Grader struct {
	D *dispatch.Dispatcher
	// Rotor is the rotor binary a verify-only grade runs (job.GradeVerify); "" is this
	// process's own executable.
	Rotor string
}

func (g *Grader) root() string { return g.D.Config.Root }

// data is the project's data directory: its jobs and rotor's state.
func (g *Grader) data() string { return g.D.Config.Data }

// Grade takes the next grading step for a grading job, given as its ticket.JobID (see
// gradeJob), and describes it for the event log ("" when there was nothing to do yet, or the
// step was a transition, which logs itself).
func (g *Grader) Grade(ctx context.Context, id ticket.ID) (string, error) {
	if !id.IsJob() {
		return "", fmt.Errorf("%s is a ticket: rotor grades jobs", id)
	}
	return g.gradeJob(ctx, id.Job)
}

// describe turns a verdict read error into a reason.
func describe(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "no verdict written"
	}
	return "invalid verdict: " + err.Error()
}

// sendFeedback sends worker its feedback. It reports false when the worker is gone (finished or
// removed) or there is none: the job then goes back to in-progress anyway and the
// reconciler replaces the worker. A busy worker is an error, so the next pass tries again.
func (g *Grader) sendFeedback(ctx context.Context, worker, text string) (bool, error) {
	if worker == "" {
		return false, nil
	}
	r, err := hc.SendWhenReady(ctx, g.D.Core, hc.SendParams{Terminal: worker, Text: text})
	switch {
	case err != nil:
		return false, fmt.Errorf("send feedback to worker %s: %w", worker, err)
	case r.Outcome == hc.SendBusy:
		return false, fmt.Errorf("send feedback to worker %s: it is %s", worker, r)
	}
	return r.Outcome == hc.SendDelivered, nil
}

// launchSpec is one grader to launch: for ticket id, in a tab named tab, in worktree, with prompt. labels
// are added to the grader's own (project, role, and the ticket it grades).
type launchSpec struct {
	id       ticket.ID
	tab      string
	worktree string
	prompt   string
	labels   map[string]string
	// argv, when set, is a plain command run instead of the grader agent: it isn't booted or
	// prompted, and finishes its turn by exiting.
	argv []string
}

// launch clears any grader of j's ticket left over, removes a stale verdict, starts a grader in a
// tab of its own in the worktree, waits for it to boot, sends its prompt and records it in rec. It
// returns the grader's address.
func (g *Grader) launch(ctx context.Context, j launchSpec, rec Record) (string, error) {
	root := g.root()
	data := g.data()
	old, err := LoadGraderRecord(data, j.id)
	if err != nil {
		return "", err
	}
	if err := g.clear(ctx, j.id, old); err != nil {
		return "", err
	}
	if err := os.Remove(VerdictPath(data, j.id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(data, VerdictDir), 0o755); err != nil {
		return "", err
	}
	space, _, err := g.D.Space(ctx)
	if err != nil {
		return "", err
	}
	labels := map[string]string{
		hc.LabelProject: g.D.Config.Project, hc.LabelRole: hc.RoleGrader, hc.LabelGrades: j.id.String(),
	}
	maps.Copy(labels, j.labels)
	argv := j.argv
	if argv == nil {
		argv = g.D.Config.Grader.Command
	}
	argv, session := dispatch.ExpandSession(argv)
	term, tab, err := app.OpenTerminalTab(ctx, g.D.App, g.D.Core, space, j.tab, hc.RunParams{
		Argv: argv,
		Cwd:  j.worktree,
		Env: dispatch.AgentEnv(map[string]string{
			EnvRoot: root, EnvVerdict: VerdictPath(data, j.id), EnvGrading: j.id.String(),
		}),
		Labels: labels,
	}, app.ShowTimeout(g.D.ShowTimeout), app.ShowPoll(g.D.Poll))
	if err != nil {
		return "", fmt.Errorf("start grader: %w", err)
	}
	undo := func(err error) (string, error) {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		return "", errors.Join(err, app.CloseTerminalTab(cleanup, g.D.App, g.D.Core, term.Address, tab.ID))
	}
	rec.Terminal, rec.Space, rec.Tab, rec.Session = term.Address, space, tab.ID, session
	if j.argv == nil {
		if err := g.D.Boot(ctx, term.Address); err != nil {
			return undo(fmt.Errorf("grader %s: %w", term.Address, err))
		}
		sent, err := hc.SendWhenReady(ctx, g.D.Core, hc.SendParams{Terminal: term.Address, Text: j.prompt})
		if err == nil && sent.Outcome != hc.SendDelivered {
			err = fmt.Errorf("it is %s", sent)
		}
		if err != nil {
			return undo(fmt.Errorf("grader %s: send prompt: %w", term.Address, err))
		}
		rec.Turn = sent.Result.Turn
	}
	if tab.ID == "" {
		rec.Space = ""
	}
	if err := saveGraderRecord(data, j.id, rec); err != nil {
		return undo(err)
	}
	return term.Address, nil
}

// clear removes the grader in rec and any other grader terminal labelled with ticket id, with
// their tabs.
func (g *Grader) clear(ctx context.Context, id ticket.ID, rec Record) error {
	terms, err := g.D.Core.List(ctx, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: g.D.Config.Project, hc.LabelRole: hc.RoleGrader, hc.LabelGrades: id.String(),
	}})
	if err != nil {
		return err
	}
	tabOf := map[string]string{}
	var addrs []string
	add := func(addr, tab string) {
		if addr == "" {
			return
		}
		if _, ok := tabOf[addr]; !ok {
			addrs = append(addrs, addr)
		}
		if tab != "" {
			tabOf[addr] = tab
		}
	}
	add(rec.Terminal, rec.Tab)
	for _, term := range terms {
		add(term.Address, term.Label(app.LabelTab))
	}
	var errs []error
	for _, addr := range addrs {
		errs = append(errs, app.CloseTerminalTab(ctx, g.D.App, g.D.Core, addr, tabOf[addr]))
	}
	return errors.Join(errs...)
}

// base is what the job's branch is diffed against: the Dispatcher's Base, else the branch the
// main checkout has out.
func (g *Grader) base(ctx context.Context) (string, error) {
	if g.D.Base != "" {
		return g.D.Base, nil
	}
	out, err := g.D.Git.Run(ctx, g.root(), "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("find the base branch: %w", err)
	}
	return strings.TrimSpace(out), nil
}

// Round is the number of times job id (its ticket.JobID) has gone in-progress → grading:
// which submission its graders judge.
func Round(data string, id ticket.ID) (int, error) {
	evs, err := events.Read(data)
	if err != nil {
		return 0, err
	}
	return RoundOf(evs, id), nil
}

// RoundOf is Round, counted in the event log evs.
func RoundOf(evs []events.Event, id ticket.ID) int {
	n := 0
	for _, e := range evs {
		if e.Ticket == id.String() && e.From == string(ticket.InProgress) && e.To == string(ticket.Grading) {
			n++
		}
	}
	return n
}

// Subjects are what job f's graders judge, as the IDs their hc.LabelGrades carry: the job itself
// (ticket.JobID) when its kind grades the whole unit; when it grades per ticket, the job itself
// first, for the round's verify gate (Grader.gate), then each of its tickets. A ticket that keeps
// its verdict this round (Record.Kept) counts as graded with no grader, and so does the gate in a
// round that needs none. A busy grader judging the job itself holds the whole step: the tickets'
// graders start only after the gate passes.
func Subjects(f *job.Job) []ticket.ID {
	fid := ticket.JobID(f.Serial)
	if f.Playbook().Grading.WholeUnit() {
		return []ticket.ID{fid}
	}
	ids := []ticket.ID{fid}
	for _, t := range f.Tickets {
		ids = append(ids, t.ID)
	}
	return ids
}

// Graded reports whether subject id (Subjects) of a job in grading round has its verdict
// collected: its grader finished and needs no more steps, it kept its verdict with no grader, or
// it is a verify gate the round doesn't need.
func Graded(data string, id ticket.ID, round int) (bool, error) {
	rec, err := LoadGraderRecord(data, id)
	return err == nil && rec.Done && rec.Round == round, err
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
