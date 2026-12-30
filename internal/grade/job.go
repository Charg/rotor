package grade

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/ticket"
)

// JobPrompt is the built-in prompt of a grader judging one ticket of a job. [grader].prompt
// in rotor.toml names a file, relative to the main checkout, that replaces it.
//
//go:embed feature-grader-prompt.md
var JobPrompt string

// JobPromptData is what the job grader prompt uses.
type JobPromptData struct {
	ID         string // the ticket, 00003/02
	Title      string
	TicketPath string
	// Job is the job's serial (00003); SpecPath its spec.
	Job      string
	JobTitle string
	SpecPath string
	Branch   string
	Worktree string
	Base     string
	Result   string // the job worker's result notes
	Verdict  string
	// Commits are the ticket's commits (its Rotor-Ticket trailer), newest first.
	Commits []string
	Verify  []string
	Problem string
	// Repo is the job's repo, named only in a project of several repos ("" otherwise).
	Repo string
}

// RenderJobPrompt renders the job grader prompt: the template file at override (relative to
// root) when set, else JobPrompt.
func RenderJobPrompt(root, override string, data JobPromptData) (string, error) {
	name, text, err := jobPrompt(root, override)
	if err != nil {
		return "", err
	}
	return dispatch.RenderTemplate("grader prompt", name, text, "", "", data)
}

// jobPrompt is the job grader prompt template in use and its name: the file at override (relative
// to root) when set, else JobPrompt.
func jobPrompt(root, override string) (name, text string, err error) {
	if override == "" {
		return "feature-grader-prompt.md", JobPrompt, nil
	}
	if !filepath.IsAbs(override) {
		override = filepath.Join(root, override)
	}
	b, err := os.ReadFile(override)
	if err != nil {
		return "", "", fmt.Errorf("grader prompt: %w", err)
	}
	return override, string(b), nil
}

// unitPrompts are the built-in prompts of whole-unit graders, by kind (job.GradeWholeUnit).
// [grader].prompt never replaces them.
var unitPrompts = map[string]struct{ name, text string }{
	job.KindBug:   {"bug-grader-prompt.md", BugPrompt},
	job.KindSpike: {"spike-grader-prompt.md", SpikePrompt},
}

// SpikePrompt is the built-in prompt of the grader judging a spike's report: every question
// answered with evidence, the recommendation following from it, a ## Conclusion consistent with
// them, and a proposal (internal/proposal) for every recommended follow-up, each grounded in the
// report.
//
//go:embed spike-grader-prompt.md
var SpikePrompt string

// BugPrompt is the built-in prompt of the grader judging a whole bug: the regression test fails
// without the fix and passes with it, the root cause, and the fix's scope.
//
//go:embed bug-grader-prompt.md
var BugPrompt string

// UnitPromptData is what a whole-unit grader's prompt uses.
type UnitPromptData struct {
	ID       string // the job, 00003
	Title    string
	SpecPath string
	// Tickets are the job's tickets, if it has any.
	Tickets  []UnitTicket
	Branch   string
	Worktree string
	Base     string
	Result   string // the worker's result notes
	Verdict  string
	// Commits are the job's commits since Base, oldest first, as "<sha> <subject>".
	Commits []string
	Verify  []string
	Problem string
	// Repo is the job's repo, named only in a project of several repos ("" otherwise).
	Repo string
	// Proposals is the worker's proposals directory (proposal.Dir), set for a kind that delivers
	// a report (a spike).
	Proposals string
}

// UnitTicket is one ticket in a whole-unit grader's prompt.
type UnitTicket struct {
	ID, Title, Path string
}

// RenderUnitPrompt renders the whole-unit grader prompt of a kind.
func RenderUnitPrompt(kind string, data UnitPromptData) (string, error) {
	p, ok := unitPrompts[kind]
	if !ok {
		return "", fmt.Errorf("no whole-unit grader prompt for kind %q", kind)
	}
	return dispatch.RenderTemplate("grader prompt", p.name, p.text, "", "", data)
}

// UnitTab is the name of the tab a whole-unit grader runs in: g-<NNNNN>.
func UnitTab(serial int) string { return "g-" + job.FormatSerial(serial) }

// JobTab is the name of the tab a job ticket's grader runs in: g-<NNNNN>-<NN>.
func JobTab(id ticket.ID) string { return fmt.Sprintf("g-%05d-%02d", id.Job, id.Number) }

// gradeJob takes the next grading step for grading job serial. Each of its tickets gets a
// grader of its own, all running at once in the job's worktree, each in a short-lived tab and
// recorded under state/graders/<NNNNN>-<NN>.json with the job's round (Round of its
// ticket.JobID). A step starts the graders this round lacks, collects the verdicts of those
// that finished (closing their tabs; an unusable verdict gets one more grader, then counts as
// failed), and once every ticket has a verdict combines them (Combine):
//
//   - satisfied: the job moves to merging, or (a kind that delivers a report, a spike) to done,
//     with its result copied to its report.md in the same transition.
//   - failed: the job fails.
//   - needs_revision: within max_attempts, the worker gets the feedback grouped by ticket (saved for
//     the next worker when it is gone), the tickets that need it go back from done to ready, and the
//     job goes back to in-progress with one more attempt. Past max_attempts the job fails.
//
// From round 2 a ticket whose satisfied verdict nothing since has touched (Regrade) keeps it
// with no grader, and when any is kept the round runs the verify gate first (gate): a failing
// gate sends the job back like a needs_revision, reopening no ticket. The round's transition
// detail names the kept tickets.
//
// A kind graded by verify alone (job.GradeVerify) is graded the same way, as a whole, but
// its "grader" is a plain terminal running `rotor grade verify` (startVerifyGrader), not an agent.
//
// A kind that grades the whole unit (job.GradeWholeUnit) has one grader per round instead,
// judging the whole job with its kind's prompt (unitPrompts), in tab g-<NNNNN>, labelled with
// the job's serial as hc.LabelGrades and recorded under state/graders/<NNNNN>-unit.json
// (GraderRecordPath); its verdict is state/verdicts/<NNNNN>.json. Its one verdict is acted on as
// above, except that needs_revision reopens no ticket.
//
// The job's own record (state/graders/<NNNNN>.json) remembers the feedback went out, so a
// restart never sends it twice.
func (g *Grader) gradeJob(ctx context.Context, serial int) (string, error) {
	data := g.data()
	f, err := job.Find(data, serial)
	if err != nil {
		return "", err
	}
	// The job is graded in its own repo: its checkout, verify, grader command and limits.
	d, err := g.D.ForJob(f)
	if err != nil {
		return "", err
	}
	g = &Grader{D: d, Rotor: g.Rotor}
	if f.Status != ticket.Grading {
		return "", fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, ticket.Grading)
	}
	fid := ticket.JobID(serial)
	round, err := Round(data, fid)
	if err != nil {
		return "", err
	}
	if grading := f.Playbook().Grading; grading.WholeUnit() {
		start := g.startUnitGrader
		if !grading.Agent() {
			start = g.startVerifyGrader
		}
		v, note, err := g.stepGrader(ctx, fid, round, grading.Agent(), func(rec Record) (string, error) {
			return start(ctx, f, rec)
		})
		if err != nil || v == nil {
			return note, err
		}
		return note, g.applyJob(ctx, f, round, []judged{{id: fid, title: f.Title(), verdict: *v}})
	}
	var notes []string
	passed, note, err := g.gate(ctx, f, round)
	if note != "" {
		notes = append(notes, note)
	}
	if err != nil || !passed {
		return strings.Join(notes, "; "), err
	}
	pending, started := false, false
	verdicts := make([]judged, len(f.Tickets))
	var kept []judged
	for i, t := range f.Tickets {
		v, note, err := g.stepGrader(ctx, t.ID, round, true, func(rec Record) (string, error) {
			return g.startJobGrader(ctx, f, t, rec)
		})
		if note != "" {
			notes = append(notes, note)
			started = true
		}
		if err != nil {
			// The graders started so far are recorded: the next step starts only the rest.
			return strings.Join(notes, "; "), err
		}
		if v == nil {
			pending = true
			continue
		}
		verdicts[i] = judged{id: t.ID, title: t.Title, verdict: *v}
		if k, ok, err := g.keptThisRound(t.ID, round); err != nil {
			return strings.Join(notes, "; "), err
		} else if ok {
			verdicts[i].keptFrom = k.Round
			kept = append(kept, verdicts[i])
		}
	}
	if started && len(kept) > 0 {
		notes = append(notes, keptNote(kept))
	}
	if pending {
		return strings.Join(notes, "; "), nil
	}
	return strings.Join(notes, "; "), g.applyJob(ctx, f, round, verdicts)
}

// gate takes the step of a per-ticket graded job's verify gate in round and reports whether it
// has passed, so its tickets' graders may go on. The first step of a round decides it: from round
// 2, the tickets Regrade keeps get a done grader record for the round marked Kept, with no
// grader, and when any is kept rotor runs the verify commands first (startVerifyGrader, under the
// job's own grader record); with none kept the job's grader record is marked done with no
// terminal and the round grades as before. A failing gate is acted on as a whole-unit
// needs_revision (applyJob): the job goes back to in-progress, no ticket reopens, and no agent
// grader starts. The note names the tickets regraded because their config changed (keep).
func (g *Grader) gate(ctx context.Context, f *job.Job, round int) (bool, string, error) {
	data := g.data()
	fid := ticket.JobID(f.Serial)
	rec, err := LoadGraderRecord(data, fid)
	if err != nil {
		return false, "", err
	}
	if rec.Round == round && rec.Done && rec.Terminal == "" {
		return true, "", nil // no gate this round
	}
	note := ""
	// A missing record reads as round 0, which a job with no submission in the event log is in.
	if rec.Round != round || rec.Terminal == "" {
		kept, stale, err := g.keep(ctx, f, round)
		if err != nil {
			return false, "", err
		}
		if len(kept) == 0 {
			return true, stale, saveGraderRecord(data, fid, Record{Round: round, Done: true})
		}
		note = join(stale, keptNote(kept)+", verify gate first")
	}
	v, start, err := g.stepGrader(ctx, fid, round, false, func(rec Record) (string, error) {
		return g.startVerifyGrader(ctx, f, rec)
	})
	note = join(note, start)
	if err != nil || v == nil {
		return false, note, err
	}
	if v.Verdict == Satisfied {
		return true, note, nil
	}
	return false, note, g.applyJob(ctx, f, round, []judged{{id: fid, title: "verify gate", verdict: *v}})
}

// keep decides which of job f's tickets keep their satisfied verdict in round (Regrade, from
// round 2), recording each with a done grader record marked Kept. A ticket already recorded so
// this round (a step that stopped short) stays kept. A verdict given under another config
// (Kept.Config, ticketConfig) is stale: its ticket is graded again whatever changed since, and
// stale says so for the event log ("" when there is none).
func (g *Grader) keep(ctx context.Context, f *job.Job, round int) (kept []judged, stale string, err error) {
	if round < 2 {
		return nil, "", nil
	}
	root := g.root()
	data := g.data()
	graded := map[ticket.ID]string{}
	saved := map[ticket.ID]Kept{}
	decided := map[ticket.ID]bool{} // kept by an earlier step of this round
	for _, t := range f.Tickets {
		k, ok, err := LoadKept(data, t.ID)
		if err != nil {
			return nil, "", err
		}
		if !ok {
			continue
		}
		saved[t.ID] = k
		_, already, err := g.keptThisRound(t.ID, round)
		if err != nil {
			return nil, "", err
		}
		if already {
			decided[t.ID] = true
			continue
		}
		config, err := g.ticketConfig(t)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", t.ID, err)
		}
		if !configMatches(k.Config, config) {
			stale = join(stale, fmt.Sprintf("regrading %s: config changed since round %d", t.ID, k.Round))
			continue
		}
		graded[t.ID] = k.Head
	}
	if len(saved) == 0 {
		return nil, "", nil
	}
	branch := or(f.Branch, dispatch.JobPlanFor(g.D.Config, f).Branch)
	_, keep, err := Regrade(ctx, g.D.Git, root, branch, f.Tickets, graded)
	if err != nil {
		return nil, "", fmt.Errorf("decide which tickets to regrade: %w", err)
	}
	for _, t := range f.Tickets {
		if !decided[t.ID] {
			if !slices.Contains(keep, t.ID) {
				continue
			}
			if err := saveGraderRecord(data, t.ID, Record{Round: round, Done: true, Kept: true}); err != nil {
				return nil, "", err
			}
		}
		kept = append(kept, judged{id: t.ID, title: t.Title, verdict: saved[t.ID].Verdict, keptFrom: saved[t.ID].Round})
	}
	return kept, stale, nil
}

// keptThisRound returns ticket id's Kept when its grader record marks it kept in round.
func (g *Grader) keptThisRound(id ticket.ID, round int) (Kept, bool, error) {
	data := g.data()
	rec, err := LoadGraderRecord(data, id)
	if err != nil || !rec.Kept || rec.Round != round {
		return Kept{}, false, err
	}
	k, ok, err := LoadKept(data, id)
	if err == nil && !ok {
		err = fmt.Errorf("%s: kept this round, but its satisfied verdict is gone", id)
	}
	return k, ok, err
}

// keptNote names the kept tickets of a round: "00002/01, 00002/03 kept from round 1".
func keptNote(kept []judged) string {
	return keptList(kept, func(id ticket.ID) string { return id.String() })
}

// keptList lists the kept tickets by the round their verdict is from, each named by name:
// "01, 03 kept from round 1; 04 kept from round 2".
func keptList(kept []judged, name func(ticket.ID) string) string {
	var rounds []int
	by := map[int][]string{}
	for _, k := range kept {
		if _, ok := by[k.keptFrom]; !ok {
			rounds = append(rounds, k.keptFrom)
		}
		by[k.keptFrom] = append(by[k.keptFrom], name(k.id))
	}
	parts := make([]string, len(rounds))
	for i, r := range rounds {
		parts[i] = fmt.Sprintf("%s kept from round %d", strings.Join(by[r], ", "), r)
	}
	return strings.Join(parts, "; ")
}

func join(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}

// stepGrader takes the grading step of subject id (a ticket, or the job itself for a whole-unit
// grade) in its job's round, starting graders with start: it returns id's verdict once there
// is one to act on, else nil and a note on what it did ("" if nothing).
//
// When the grader is an agent (agent), the account hold (internal/limit) stops it starting one, and
// a grader that went idle with no verdict on an API refusal (limit.Check, which raises the hold)
// is left as it is: no verdict, no unusable round, its terminal open for the resume.
func (g *Grader) stepGrader(ctx context.Context, id ticket.ID, round int, agent bool, start func(Record) (string, error)) (*Verdict, string, error) {
	data := g.data()
	rec, err := LoadGraderRecord(data, id)
	if err != nil {
		return nil, "", err
	}
	if rec.Kept && rec.Round == round {
		k, ok, err := LoadKept(data, id)
		if err == nil && !ok {
			err = errors.New("kept this round, but its satisfied verdict is gone")
		}
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", id, err)
		}
		return &k.Verdict, "", nil
	}
	if rec.Terminal == "" || rec.Round != round {
		if held, err := g.held(agent); err != nil || held {
			return nil, "", err
		}
		addr, err := start(Record{Round: round})
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", id, err)
		}
		return nil, fmt.Sprintf("grader %s for %s%s", addr, id, g.session(id)), nil
	}
	if rec.Done {
		if rec.Unusable != "" {
			return unusable(rec.Unusable), "", nil
		}
		v, err := ReadVerdict(data, id)
		if err != nil {
			return nil, "", fmt.Errorf("%s: verdict changed after it was accepted: %w", id, err)
		}
		return &v, "", nil
	}

	// A grader was started this round. Wait for it to finish its turn.
	term, err := g.D.Core.Get(ctx, rec.Terminal)
	switch {
	case hc.IsKind(err, hc.KindNotFound):
	case err != nil:
		return nil, "", err
	case Busy(term):
		return nil, "", nil
	case term.Live() && term.LiveState().Phase == hc.PhaseIdle && term.Turn <= rec.Turn:
		// Idle, but not since the prompt went in: a stale idle.
		return nil, "", nil
	}

	found := err == nil
	v, verr := ReadVerdict(data, id)
	if verr != nil && agent {
		wait, bricked, err := g.interrupted(id, rec, term, found)
		if err != nil || wait {
			return nil, "", err
		}
		if bricked {
			return g.replace(ctx, id, rec, start)
		}
	}
	if err := g.clear(ctx, id, rec); err != nil {
		return nil, "", err
	}
	if verr != nil {
		problem := describe(verr)
		if rec.Retries == 0 {
			addr, err := start(Record{Round: round, Retries: 1, Problem: problem})
			if err != nil {
				return nil, "", fmt.Errorf("%s: %w", id, err)
			}
			return nil, fmt.Sprintf("%s: %s; retrying with grader %s%s", id, problem, addr, g.session(id)), nil
		}
		rec.Done, rec.Unusable = true, problem
		if err := recordVerdict(data, id, rec, *unusable(problem)); err != nil {
			return nil, "", err
		}
		if err := saveGraderRecord(data, id, rec); err != nil {
			return nil, "", err
		}
		return unusable(problem), fmt.Sprintf("%s: grader gave no usable verdict twice: %s", id, problem), nil
	}
	if err := recordVerdict(data, id, rec, v); err != nil {
		return nil, "", err
	}
	rec.Done = true
	if err := saveGraderRecord(data, id, rec); err != nil {
		return nil, "", err
	}
	return &v, "", nil
}

// held reports whether the account hold stops an agent grader starting now (agent says the
// grader is one).
func (g *Grader) held(agent bool) (bool, error) {
	if !agent {
		return false, nil
	}
	_, held, err := limit.Held(g.data(), time.Now())
	return held, err
}

// interrupted applies the account hold's rule (limit.Interrupted) to the grader of id in rec,
// which finished its turn with no usable verdict: wait leaves it as it is, bricked replaces it.
// found says the core still has its terminal, term.
func (g *Grader) interrupted(id ticket.ID, rec Record, term hc.Terminal, found bool) (wait, bricked bool, err error) {
	a := limit.Agent{Terminal: rec.Terminal, Role: hc.RoleGrader, Job: job.FormatSerial(id.Job), Subject: id.String(),
		Session: rec.Session, Turn: term.Turn}
	idle := found && term.Live() && term.LiveState().Phase == hc.PhaseIdle
	return limit.Interrupted(g.data(), a, idle, rec.Retries, limit.BackoffFor(g.D.Config), time.Now())
}

// replace closes id's grader in rec, whose session can't carry on after the account hold, and
// starts another for the same round with the same retries: the bricked turn isn't counted. The new
// grader is watched in its place (limit.Replaced). The note names both sessions.
func (g *Grader) replace(ctx context.Context, id ticket.ID, rec Record, start func(Record) (string, error)) (*Verdict, string, error) {
	data := g.data()
	if err := g.clear(ctx, id, rec); err != nil {
		return nil, "", err
	}
	addr, err := start(Record{Round: rec.Round, Retries: rec.Retries, Problem: rec.Problem})
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", id, err)
	}
	next, err := LoadGraderRecord(data, id)
	if err != nil {
		return nil, "", err
	}
	if err := limit.Replaced(data, rec.Terminal, next.Terminal, next.Session, next.Turn); err != nil {
		return nil, "", err
	}
	// The note ends in a start note's form (grader <addr> for <id>, session <id>) so cost.Refs counts
	// the replacement's session.
	return nil, fmt.Sprintf("%s: grader %s (session %s) can't carry on after the usage limit; replaced by grader %s for %s%s",
		id, rec.Terminal, rec.Session, addr, id, dispatch.SessionDetail(next.Session)), nil
}

// session is what the note on starting id's grader gains for its session (dispatch.SessionDetail),
// read back from the record launch just wrote.
func (g *Grader) session(id ticket.ID) string {
	rec, err := LoadGraderRecord(g.data(), id)
	if err != nil {
		return ""
	}
	return dispatch.SessionDetail(rec.Session)
}

// unusable is the verdict of a ticket whose graders gave no usable verdict twice.
func unusable(problem string) *Verdict {
	return &Verdict{Verdict: Failed, Feedback: "grader gave no usable verdict twice: " + problem}
}

// startJobGrader starts a grader for ticket t of job f.
func (g *Grader) startJobGrader(ctx context.Context, f *job.Job, t *ticket.Ticket, rec Record) (string, error) {
	root := g.root()
	data := g.data()
	plan := dispatch.JobPlanFor(g.D.Config, f)
	worktree, branch := or(f.Worktree, plan.Worktree), or(f.Branch, plan.Branch)
	base, err := g.base(ctx)
	if err != nil {
		return "", err
	}
	commits, err := job.TicketCommits(ctx, g.D.Git, root, branch, t.ID)
	if err != nil {
		return "", fmt.Errorf("find the ticket's commits: %w", err)
	}
	if rec.Head, err = g.branchHead(ctx, f); err != nil {
		return "", err
	}
	if rec.Config, err = g.ticketConfig(t); err != nil {
		return "", err
	}
	prompt, err := RenderJobPrompt(root, g.D.Config.Grader.Prompt, JobPromptData{
		ID: t.ID.String(), Title: t.Title, TicketPath: t.Path,
		Job: f.ID(), JobTitle: f.Title(), SpecPath: f.Path,
		Branch: branch, Worktree: worktree, Base: base,
		Result: job.ResultPath(data, f.Serial), Verdict: VerdictPath(data, t.ID),
		Commits: commits, Verify: g.D.Config.Verify, Problem: rec.Problem, Repo: dispatch.PromptRepo(g.D.Config),
	})
	if err != nil {
		return "", err
	}
	return g.launch(ctx, launchSpec{
		id: t.ID, tab: JobTab(t.ID), worktree: worktree, prompt: prompt,
		labels: map[string]string{hc.LabelJob: f.ID()},
	}, rec)
}

// judged is one subject's verdict: a ticket's, or the whole job's (ticket.JobID).
type judged struct {
	id      ticket.ID
	title   string
	verdict Verdict
	// keptFrom, for a ticket that kept its satisfied verdict with no grader (Regrade), is the
	// round that verdict is from.
	keptFrom int
}

// startUnitGrader starts the one grader judging the whole of job f (job.GradeWholeUnit).
func (g *Grader) startUnitGrader(ctx context.Context, f *job.Job, rec Record) (string, error) {
	root := g.root()
	data := g.data()
	plan := dispatch.JobPlanFor(g.D.Config, f)
	worktree, branch := or(f.Worktree, plan.Worktree), or(f.Branch, plan.Branch)
	base, err := g.base(ctx)
	if err != nil {
		return "", err
	}
	out, err := g.D.Git.Run(ctx, root, "log", "--reverse", "--format=%h %s", base+".."+branch, "--")
	if err != nil {
		return "", fmt.Errorf("list the job's commits: %w", err)
	}
	var commits []string
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line != "" {
			commits = append(commits, line)
		}
	}
	id := ticket.JobID(f.Serial)
	pd := UnitPromptData{
		ID: f.ID(), Title: f.Title(), SpecPath: f.Path, Branch: branch, Worktree: worktree, Base: base,
		Result: job.ResultPath(data, f.Serial), Verdict: VerdictPath(data, id),
		Commits: commits, Verify: g.D.Config.Verify, Problem: rec.Problem, Repo: dispatch.PromptRepo(g.D.Config),
	}
	for _, t := range f.Tickets {
		pd.Tickets = append(pd.Tickets, UnitTicket{ID: t.ID.String(), Title: t.Title, Path: t.Path})
	}
	if f.Playbook().Deliverable == job.DeliverReport {
		pd.Proposals = proposal.Dir(data, f.Serial)
	}
	prompt, err := RenderUnitPrompt(f.Playbook().Kind, pd)
	if err != nil {
		return "", err
	}
	if rec.Head, err = g.branchHead(ctx, f); err != nil {
		return "", err
	}
	return g.launch(ctx, launchSpec{
		id: id, tab: UnitTab(f.Serial), worktree: worktree, prompt: prompt,
		labels: map[string]string{hc.LabelJob: f.ID()},
	}, rec)
}

// VerifyArgs are the arguments, after the rotor binary, of the command a verify-only grade runs
// in job serial's worktree, diffing its branch against base.
func VerifyArgs(serial int, base string) []string {
	return []string{"grade", "verify", "--base", base, job.FormatSerial(serial)}
}

// startVerifyGrader starts the plain terminal grading job f by verify alone
// (job.GradeVerify): `rotor grade verify` in its worktree, which writes the verdict and exits.
// It takes the whole-unit grader's tab, labels, record and verdict path.
func (g *Grader) startVerifyGrader(ctx context.Context, f *job.Job, rec Record) (string, error) {
	plan := dispatch.JobPlanFor(g.D.Config, f)
	base, err := g.base(ctx)
	if err != nil {
		return "", err
	}
	bin := g.Rotor
	if bin == "" {
		if bin, err = os.Executable(); err != nil {
			return "", fmt.Errorf("find the rotor binary: %w", err)
		}
	}
	if rec.Head, err = g.branchHead(ctx, f); err != nil {
		return "", err
	}
	return g.launch(ctx, launchSpec{
		id: ticket.JobID(f.Serial), tab: UnitTab(f.Serial), worktree: or(f.Worktree, plan.Worktree),
		labels: map[string]string{hc.LabelJob: f.ID()},
		argv:   append([]string{bin}, VerifyArgs(f.Serial, base)...),
	}, rec)
}

// applyJob acts on job f's combined verdict: one per ticket, or one for the whole job.
func (g *Grader) applyJob(ctx context.Context, f *job.Job, round int, verdicts []judged) error {
	data := g.data()
	kinds := make([]string, len(verdicts))
	met, total := 0, 0
	for i, j := range verdicts {
		kinds[i] = j.verdict.Verdict
		met, total = met+j.verdict.Met(), total+len(j.verdict.Criteria)
	}
	// which lists the subjects whose verdict is kind, with the first line of their feedback.
	which := func(kind string) (ids []string, items []TicketFeedback) {
		for _, j := range verdicts {
			if j.verdict.Verdict == kind {
				ids = append(ids, j.id.String()+": "+firstLine(j.verdict.Feedback))
				items = append(items, TicketFeedback{ID: j.id, Title: j.title, Feedback: j.verdict.Feedback})
			}
		}
		return ids, items
	}
	criteria := fmt.Sprintf("%d/%d criteria met", met, total)
	fid := ticket.JobID(f.Serial)
	pb := f.Playbook()
	// gate: the one verdict is a per-ticket job's verify gate (Grader.gate), acted on as a
	// whole-unit verdict of a kind graded by verify alone.
	gate := !pb.Grading.WholeUnit() && len(verdicts) == 1 && verdicts[0].id.IsJob()
	whole := pb.Grading.WholeUnit() || gate
	report := pb.Deliverable == job.DeliverReport
	var kept []judged
	for _, j := range verdicts {
		if j.keptFrom > 0 {
			kept = append(kept, j)
		}
	}
	keptNames := keptList(kept, func(id ticket.ID) string { return fmt.Sprintf("%02d", id.Number) })

	switch Combine(kinds) {
	case Satisfied:
		// A satisfied job moves to review (a reviewed kind, review on) or merging for its PR, or
		// straight to done with its result kept as the report, in the same transition.
		satisfied := pb.Satisfied(g.D.Config.Review.Enabled)
		if report {
			return g.finishJob(f, satisfied, "satisfied: report kept, "+criteria, func(f *job.Job) error {
				if err := job.KeepReport(data, f); err != nil {
					return err
				}
				if err := proposal.Keep(proposal.Dir(data, f.Serial), proposal.KeptDir(f)); err != nil {
					return err
				}
				return g.keepPrototypes(ctx, f)
			})
		}
		if err := g.saveGradedHead(f, round, verdicts); err != nil {
			return err
		}
		if whole {
			return g.finishJob(f, satisfied, "satisfied: whole job, "+criteria, nil)
		}
		count := fmt.Sprintf("%d ticket%s", len(f.Tickets), plural(len(f.Tickets), "s"))
		if len(kept) > 0 {
			count += " (" + keptNames + ")"
		}
		return g.finishJob(f, satisfied, "satisfied: "+count+", "+criteria, nil)
	case Failed:
		ids, _ := which(Failed)
		detail := "grader: failed (" + criteria + "): " + strings.Join(ids, "; ")
		if len(kept) > 0 {
			detail += "; " + keptNames
		}
		return g.finishJob(f, ticket.Failed, detail, nil)
	}

	ids, items := which(NeedsRevision)
	limit := g.D.Config.MaxAttempts
	if f.Attempts >= limit {
		return g.finishJob(f, ticket.Failed, fmt.Sprintf("needs revision after %d attempts (max_attempts %d): %s",
			f.Attempts, limit, strings.Join(ids, "; ")), nil)
	}
	n := f.Attempts + 1
	var detail string
	switch {
	case gate:
		detail = fmt.Sprintf("needs revision (verify gate failed, %s), attempt %d/%d", criteria, n, limit)
	case whole:
		detail = fmt.Sprintf("needs revision (%s), attempt %d/%d", criteria, n, limit)
	default:
		reopen := make([]string, len(items))
		for i, it := range items {
			reopen[i] = fmt.Sprintf("%02d", it.ID.Number)
		}
		detail = fmt.Sprintf("needs revision (%s), attempt %d/%d: tickets %s back to ready", criteria, n, limit, strings.Join(reopen, ", "))
		if len(kept) > 0 {
			detail += "; " + keptNames
		}
	}

	rec, err := LoadRecord(data, fid)
	if err != nil {
		return err
	}
	if !rec.Sent || rec.Round != round {
		text := JobFeedback(n, limit, items)
		if report {
			text = ReportFeedback(n, limit, items[0].Feedback)
		} else if whole {
			grading := pb.Grading
			if gate {
				grading = job.GradeVerify
			}
			text = UnitFeedback(n, limit, fid, grading, len(f.Tickets) == 0, items[0].Feedback)
		}
		told, err := g.sendFeedback(ctx, f, text)
		if err != nil {
			return err
		}
		switch told {
		case dispatch.Parked:
			// The goal is held: the worker hears of it once the goal is active again.
			if err := ticket.SaveFeedback(data, fid, text); err != nil {
				return err
			}
			detail += "; " + dispatch.ParkedDetail(f.Goal, "feedback")
		case dispatch.Gone:
			// The reconciler replaces the worker; its successor gets the feedback in its first prompt.
			if err := ticket.SaveFeedback(data, fid, text); err != nil {
				return err
			}
			detail += "; worker " + f.Worker + " is gone, feedback saved for the next worker"
		case dispatch.Queued:
			detail += "; " + dispatch.QueuedDetail(f.Worker, "feedback")
		}
		if err := saveRecord(data, fid, Record{Round: round, Sent: true}); err != nil {
			return err
		}
	}
	for _, it := range items {
		if it.ID.IsJob() {
			continue // a whole-unit verdict reopens no ticket
		}
		t := f.Ticket(it.ID.Number)
		if t == nil || t.Status != ticket.Done {
			continue // reopened by an earlier step that stopped short
		}
		if _, _, err := ticket.Transition(data, ticket.Request{
			ID: t.ID, From: ticket.Done, To: ticket.Ready, Actor: ticket.Rotor,
			Detail: fmt.Sprintf("needs revision: job %s attempt %d/%d", f.ID(), n, limit),
		}); err != nil {
			return err
		}
	}
	return g.finishJob(f, ticket.InProgress, detail, func(f *job.Job) error {
		f.SetAttempts(n)
		return nil
	})
}

// finishJob moves job f out of grading and forgets the round's records.
func (g *Grader) finishJob(f *job.Job, to ticket.Status, detail string, edit func(*job.Job) error) error {
	data := g.data()
	if _, _, err := job.Transition(data, job.Request{
		Serial: f.Serial, From: ticket.Grading, To: to, Actor: ticket.Rotor, Detail: detail, Edit: edit,
	}); err != nil {
		return err
	}
	for _, t := range f.Tickets {
		if err := removeRecord(data, t.ID); err != nil {
			return err
		}
	}
	fid := ticket.JobID(f.Serial)
	if err := removeGraderRecord(data, fid); err != nil {
		return err
	}
	return removeRecord(data, fid)
}

// GradedHeadPath is where the branch head of job serial's last satisfied grading is kept:
// <data>/state/graded/<NNNNN>.head. An auto-accept (local_accept auto) pushes only that commit when
// the job has no approving review report.
func GradedHeadPath(data string, serial int) string {
	return filepath.Join(data, home.State, "graded", job.FormatSerial(serial)+".head")
}

// LoadGradedHead reads job serial's graded head (GradedHeadPath), "" when it has none.
func LoadGradedHead(data string, serial int) (string, error) {
	b, err := os.ReadFile(GradedHeadPath(data, serial))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

// branchHead is the commit job f's branch is at now: what a grader started now judges
// (Record.Head).
func (g *Grader) branchHead(ctx context.Context, f *job.Job) (string, error) {
	branch := or(f.Branch, dispatch.JobPlanFor(g.D.Config, f).Branch)
	head, err := g.D.Git.Rev(ctx, g.root(), branch)
	if err != nil {
		return "", fmt.Errorf("find %s's head: %w", branch, err)
	}
	return strings.TrimSpace(head), nil
}

// saveGradedHead keeps, as job f's graded head (GradedHeadPath), the commit this round's graders
// judged: the Head each grader record of verdicts (and the round's verify gate, when it ran)
// saved at launch, never the branch's tip now, since the worker may commit during grading. When
// they disagree, or one is unknown, it keeps none (removes the file): auto-accept then needs an
// approving report at the tip. A kept ticket's verdict adds no head of its own. Written only
// when it changes.
func (g *Grader) saveGradedHead(f *job.Job, round int, verdicts []judged) error {
	data := g.data()
	ids := []ticket.ID{}
	for _, j := range verdicts {
		if j.keptFrom == 0 {
			ids = append(ids, j.id)
		}
	}
	if fid := ticket.JobID(f.Serial); !slices.Contains(ids, fid) {
		if rec, err := LoadGraderRecord(data, fid); err == nil && rec.Round == round && rec.Head != "" {
			ids = append(ids, fid)
		}
	}
	head := ""
	for i, id := range ids {
		rec, err := LoadGraderRecord(data, id)
		if err != nil {
			return err
		}
		if rec.Head == "" || (i > 0 && rec.Head != head) {
			head = ""
			break
		}
		head = rec.Head
	}
	path := GradedHeadPath(data, f.Serial)
	old, err := LoadGradedHead(data, f.Serial)
	if err != nil || old == head {
		return err
	}
	if head == "" {
		return removeVerdictFile(path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(head+"\n"), 0o644)
}

// removeVerdictFile removes path, missing or not.
func removeVerdictFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// keepPrototypes copies the files spike f's branch changed against the base, at the branch tip,
// to job.PrototypesPath(f): the branch is deleted once the spike is done.
func (g *Grader) keepPrototypes(ctx context.Context, f *job.Job) error {
	root := g.root()
	branch := or(f.Branch, dispatch.JobPlanFor(g.D.Config, f).Branch)
	base, err := g.base(ctx)
	if err != nil {
		return err
	}
	files, err := g.D.Git.ChangedFiles(ctx, root, base, branch)
	if err != nil {
		return fmt.Errorf("list the spike's prototypes: %w", err)
	}
	return job.KeepPrototypes(f, files, func(path string) ([]byte, error) {
		return g.D.Git.ReadFile(ctx, root, branch, path)
	})
}
