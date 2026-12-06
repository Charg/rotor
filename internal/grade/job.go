package grade

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"strings"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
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
}

// RenderJobPrompt renders the job grader prompt: the template file at override (relative to
// root) when set, else JobPrompt.
func RenderJobPrompt(root, override string, data JobPromptData) (string, error) {
	return dispatch.RenderTemplate("grader prompt", "feature-grader-prompt.md", JobPrompt, root, override, data)
}

// unitPrompts are the built-in prompts of whole-unit graders, by kind (job.GradeWholeUnit).
// [grader].prompt never replaces them.
var unitPrompts = map[string]struct{ name, text string }{
	job.KindBug:   {"bug-grader-prompt.md", BugPrompt},
	job.KindSpike: {"spike-grader-prompt.md", SpikePrompt},
}

// SpikePrompt is the built-in prompt of the grader judging a spike's report: every question
// answered with evidence, the recommendation following from it, and the follow-ups raised as
// concerns.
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
// recorded under .rotor/graders/<NNNNN>-<NN>.json with the job's round (Round of its
// ticket.JobID). A step starts the graders this round lacks, collects the verdicts of those
// that finished (closing their tabs; an unusable verdict gets one more grader, then counts as
// failed), and once every ticket has a verdict combines them (Combine):
//
//   - satisfied: the job moves to review, or (a kind that delivers a report, a spike) to done,
//     with its result copied to its report.md in the same transition.
//   - failed: the job fails.
//   - needs_revision: within max_attempts, the worker gets the feedback grouped by ticket (saved for
//     the next worker when it is gone), the tickets that need it go back from done to ready, and the
//     job goes back to in-progress with one more attempt. Past max_attempts the job fails.
//
// A kind graded by verify alone (job.GradeVerify) is graded the same way, as a whole, but
// its "grader" is a plain terminal running `rotor grade verify` (startVerifyGrader), not an agent.
//
// A kind that grades the whole unit (job.GradeWholeUnit) has one grader per round instead,
// judging the whole job with its kind's prompt (unitPrompts), in tab g-<NNNNN>, labelled with
// the job's serial as hc.LabelGrades and recorded under .rotor/graders/<NNNNN>-unit.json
// (GraderRecordPath); its verdict is .rotor/verdicts/<NNNNN>.json. Its one verdict is acted on as
// above, except that needs_revision reopens no ticket.
//
// The job's own record (.rotor/graders/<NNNNN>.json) remembers the feedback went out, so a
// restart never sends it twice.
func (g *Grader) gradeJob(ctx context.Context, serial int) (string, error) {
	root := g.root()
	f, err := job.Find(root, serial)
	if err != nil {
		return "", err
	}
	if f.Status != ticket.Grading {
		return "", fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, ticket.Grading)
	}
	fid := ticket.JobID(serial)
	round, err := Round(root, fid)
	if err != nil {
		return "", err
	}
	if grading := f.Playbook().Grading; grading.WholeUnit() {
		start := g.startUnitGrader
		if !grading.Agent() {
			start = g.startVerifyGrader
		}
		v, note, err := g.stepGrader(ctx, fid, round, func(rec Record) (string, error) {
			return start(ctx, f, rec)
		})
		if err != nil || v == nil {
			return note, err
		}
		return note, g.applyJob(ctx, f, round, []judged{{id: fid, title: f.Title(), verdict: *v}})
	}
	var notes []string
	pending := false
	verdicts := make([]judged, len(f.Tickets))
	for i, t := range f.Tickets {
		v, note, err := g.stepGrader(ctx, t.ID, round, func(rec Record) (string, error) {
			return g.startJobGrader(ctx, f, t, rec)
		})
		if note != "" {
			notes = append(notes, note)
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
	}
	if pending {
		return strings.Join(notes, "; "), nil
	}
	return strings.Join(notes, "; "), g.applyJob(ctx, f, round, verdicts)
}

// stepGrader takes the grading step of subject id (a ticket, or the job itself for a whole-unit
// grade) in its job's round, starting graders with start: it returns id's verdict once there
// is one to act on, else nil and a note on what it did ("" if nothing).
func (g *Grader) stepGrader(ctx context.Context, id ticket.ID, round int, start func(Record) (string, error)) (*Verdict, string, error) {
	root := g.root()
	rec, err := LoadGraderRecord(root, id)
	if err != nil {
		return nil, "", err
	}
	if rec.Terminal == "" || rec.Round != round {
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
		v, err := ReadVerdict(root, id)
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

	v, verr := ReadVerdict(root, id)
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
		if err := recordVerdict(root, id, round, rec.Head, *unusable(problem)); err != nil {
			return nil, "", err
		}
		if err := saveGraderRecord(root, id, rec); err != nil {
			return nil, "", err
		}
		return unusable(problem), fmt.Sprintf("%s: grader gave no usable verdict twice: %s", id, problem), nil
	}
	if err := recordVerdict(root, id, round, rec.Head, v); err != nil {
		return nil, "", err
	}
	rec.Done = true
	if err := saveGraderRecord(root, id, rec); err != nil {
		return nil, "", err
	}
	return &v, "", nil
}

// session is what the note on starting id's grader gains for its session (dispatch.SessionDetail),
// read back from the record launch just wrote.
func (g *Grader) session(id ticket.ID) string {
	rec, err := LoadGraderRecord(g.root(), id)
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
	head, err := g.D.Git.Run(ctx, root, "rev-parse", "--verify", branch+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("find the branch's head: %w", err)
	}
	rec.Head = strings.TrimSpace(head)
	prompt, err := RenderJobPrompt(root, g.D.Config.Grader.Prompt, JobPromptData{
		ID: t.ID.String(), Title: t.Title, TicketPath: t.Path,
		Job: f.ID(), JobTitle: f.Title(), SpecPath: f.Path,
		Branch: branch, Worktree: worktree, Base: base,
		Result: job.ResultPath(root, f.Serial), Verdict: VerdictPath(root, t.ID),
		Commits: commits, Verify: g.D.Config.Verify, Problem: rec.Problem,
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
}

// startUnitGrader starts the one grader judging the whole of job f (job.GradeWholeUnit).
func (g *Grader) startUnitGrader(ctx context.Context, f *job.Job, rec Record) (string, error) {
	root := g.root()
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
	data := UnitPromptData{
		ID: f.ID(), Title: f.Title(), SpecPath: f.Path, Branch: branch, Worktree: worktree, Base: base,
		Result: job.ResultPath(root, f.Serial), Verdict: VerdictPath(root, id),
		Commits: commits, Verify: g.D.Config.Verify, Problem: rec.Problem,
	}
	for _, t := range f.Tickets {
		data.Tickets = append(data.Tickets, UnitTicket{ID: t.ID.String(), Title: t.Title, Path: t.Path})
	}
	prompt, err := RenderUnitPrompt(f.Playbook().Kind, data)
	if err != nil {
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
	return g.launch(ctx, launchSpec{
		id: ticket.JobID(f.Serial), tab: UnitTab(f.Serial), worktree: or(f.Worktree, plan.Worktree),
		labels: map[string]string{hc.LabelJob: f.ID()},
		argv:   append([]string{bin}, VerifyArgs(f.Serial, base)...),
	}, rec)
}

// applyJob acts on job f's combined verdict: one per ticket, or one for the whole job.
func (g *Grader) applyJob(ctx context.Context, f *job.Job, round int, verdicts []judged) error {
	root := g.root()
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
	whole := pb.Grading.WholeUnit()
	report := pb.Deliverable == job.DeliverReport

	switch Combine(kinds) {
	case Satisfied:
		// A satisfied job moves to review for its PR, or straight to done with its result kept
		// as the report, in the same transition.
		satisfied := pb.Satisfied()
		if report {
			return g.finishJob(f, satisfied, "satisfied: report kept, "+criteria, func(f *job.Job) error {
				if err := job.KeepReport(root, f); err != nil {
					return err
				}
				return g.keepPrototypes(ctx, f)
			})
		}
		if whole {
			return g.finishJob(f, satisfied, "satisfied: whole job, "+criteria, nil)
		}
		return g.finishJob(f, satisfied,
			fmt.Sprintf("satisfied: %d ticket%s, %s", len(f.Tickets), plural(len(f.Tickets), "s"), criteria), nil)
	case Failed:
		ids, _ := which(Failed)
		return g.finishJob(f, ticket.Failed, "grader: failed ("+criteria+"): "+strings.Join(ids, "; "), nil)
	}

	ids, items := which(NeedsRevision)
	limit := g.D.Config.MaxAttempts
	if f.Attempts >= limit {
		return g.finishJob(f, ticket.Failed, fmt.Sprintf("needs revision after %d attempts (max_attempts %d): %s",
			f.Attempts, limit, strings.Join(ids, "; ")), nil)
	}
	n := f.Attempts + 1
	var detail string
	if whole {
		detail = fmt.Sprintf("needs revision (%s), attempt %d/%d", criteria, n, limit)
	} else {
		reopen := make([]string, len(items))
		for i, it := range items {
			reopen[i] = fmt.Sprintf("%02d", it.ID.Number)
		}
		detail = fmt.Sprintf("needs revision (%s), attempt %d/%d: tickets %s back to ready", criteria, n, limit, strings.Join(reopen, ", "))
	}

	rec, err := LoadRecord(root, fid)
	if err != nil {
		return err
	}
	if !rec.Sent || rec.Round != round {
		text := JobFeedback(n, limit, items)
		if report {
			text = ReportFeedback(n, limit, items[0].Feedback)
		} else if whole {
			text = UnitFeedback(n, limit, fid, pb.Grading, len(f.Tickets) == 0, items[0].Feedback)
		}
		sent, err := g.sendFeedback(ctx, f.Worker, text)
		if err != nil {
			return err
		}
		if !sent {
			// The reconciler replaces the worker; its successor gets the feedback in its first prompt.
			if err := ticket.SaveFeedback(root, fid, text); err != nil {
				return err
			}
			detail += "; worker " + f.Worker + " is gone, feedback saved for the next worker"
		}
		if err := saveRecord(root, fid, Record{Round: round, Sent: true}); err != nil {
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
		if _, _, err := ticket.Transition(root, ticket.Request{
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
	root := g.root()
	if _, _, err := job.Transition(root, job.Request{
		Serial: f.Serial, From: ticket.Grading, To: to, Actor: ticket.Rotor, Detail: detail, Edit: edit,
	}); err != nil {
		return err
	}
	for _, t := range f.Tickets {
		if err := removeRecord(root, t.ID); err != nil {
			return err
		}
	}
	fid := ticket.JobID(f.Serial)
	if err := removeGraderRecord(root, fid); err != nil {
		return err
	}
	return removeRecord(root, fid)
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
