package review

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/pause"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/ticket"
)

// EnvFindings is where a reviewer writes its findings, or the judge its report.
const EnvFindings = "ROTOR_FINDINGS"

// Stage takes a job in review through its round, one idempotent step per reconciler pass. It
// starts agents the way the Dispatcher starts workers: same core, app, space and timings.
//
// A round is the job's n-th entry into review (RoundOf). Its first step resolves the commit under
// review (the branch head, kept in every record of the round) and starts every enabled reviewer
// (config.Reviewers) at once, each in a review worktree of its own (dispatch.AddReviewWorktree)
// and a short-lived tab r-<NNNNN>-<name>, recorded at RecordPath; one whose when globs
// match no file of the job's diff (config.Reviewer.Applies) is recorded as Skipped instead. A later
// step collects each reviewer that finished: its findings are kept at RoundPath, its tab closed and
// its worktree removed; unusable findings get one more reviewer, then count as failed. Once every
// reviewer has reported, failed or been skipped, the judge starts the same way (tab j-<NNNNN>) and
// writes the report, kept at ReportPath and RoundPath; a judge failing twice fails the job. The report decides: approved →
// merging; changes_requested → back to in-progress with the findings sent to the worker (parked
// when it is gone), or failed once max_review_rounds send-backs are used up.
type Stage struct {
	D *dispatch.Dispatcher
}

func (s *Stage) root() string       { return s.D.Config.Root }
func (s *Stage) data() string       { return s.D.Config.Data }
func (s *Stage) cfg() config.Config { return s.D.Config }

// forJob returns a Stage working in job f's repo (dispatch.Dispatcher.ForJob).
func (s *Stage) forJob(f *job.Job) (*Stage, error) {
	d, err := s.D.ForJob(f)
	if err != nil {
		return nil, err
	}
	return &Stage{D: d}, nil
}

// Review takes the next review step for a job in review, given as its ticket.JobID, and describes
// it for the event log ("" when there was nothing to do yet, or the step was a transition, which
// logs itself).
func (s *Stage) Review(ctx context.Context, id ticket.ID) (string, error) {
	data := s.data()
	if !id.IsJob() {
		return "", fmt.Errorf("%s is a ticket: rotor reviews jobs", id)
	}
	f, err := job.Find(data, id.Job)
	if err != nil {
		return "", err
	}
	// The job is reviewed in its own repo: its checkout, [review] and reviewers.
	if s, err = s.forJob(f); err != nil {
		return "", err
	}
	if f.Status != ticket.Review {
		return "", fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, ticket.Review)
	}
	if !s.cfg().Review.Enabled {
		return "", s.finish(ctx, f, ticket.Merging, "review is off ([review] enabled = false)")
	}
	reviewers := s.cfg().Reviewers()
	if len(reviewers) == 0 {
		return "", s.finish(ctx, f, ticket.Merging, "no reviewer is enabled")
	}
	evs, err := events.Read(data)
	if err != nil {
		return "", err
	}
	round := RoundOf(evs, f.Serial)
	judge, err := LoadRecord(data, f.Serial, Judge)
	if err != nil {
		return "", err
	}
	if judge.Round == round {
		switch judge.State {
		case Done:
			return "", s.act(ctx, f, round, evs, judge)
		case GaveUp:
			return "", s.finish(ctx, f, ticket.Failed, "review: the judge gave no usable report twice: "+judge.Problem)
		}
	}
	sha, started, err := s.sha(ctx, f, round, reviewers)
	if err != nil {
		return "", err
	}
	changed := s.changed(ctx, sha)
	notKept := ""
	if !started {
		note, kept, err := s.keep(ctx, f, round, sha, applying(reviewers, changed))
		if err != nil || kept {
			return note, err
		}
		notKept = note
	}

	var notes []string
	pending := false
	for _, r := range reviewers {
		note, done, err := s.stepReviewer(ctx, f, round, sha, r, changed)
		if note != "" {
			notes = append(notes, note)
		}
		if err != nil {
			// The reviewers started so far are recorded: the next step starts only the rest.
			return strings.Join(notes, "; "), err
		}
		pending = pending || !done
	}
	// Only beside something the step did: a step whose reviewers all wait for a slot decides the
	// approval again, and must not log it each pass.
	if notKept != "" && len(notes) > 0 {
		notes = append([]string{notKept}, notes...)
	}
	if pending {
		return strings.Join(notes, "; "), nil
	}
	if judge.Round != round || judge.State == "" {
		// The reviewers' last step may be this one: a pause the plan saw no reason to apply still
		// holds the judge back.
		if _, paused, err := pause.Read(s.data()); paused {
			return strings.Join(notes, "; "), nil
		} else if err != nil {
			return strings.Join(notes, "; "), err
		}
	}
	note, err := s.stepJudge(ctx, f, round, sha, reviewers, judge)
	if note != "" {
		notes = append(notes, note)
	}
	return strings.Join(notes, "; "), err
}

// sha is the commit round reviews: the one its records already name, else the head of the job's
// branch. started reports whether any agent of the round has a record.
func (s *Stage) sha(ctx context.Context, f *job.Job, round int, reviewers []config.Reviewer) (sha string, started bool, err error) {
	names := []string{Judge}
	for _, r := range reviewers {
		names = append(names, r.Name)
	}
	for _, name := range names {
		rec, err := LoadRecord(s.data(), f.Serial, name)
		if err != nil {
			return "", false, err
		}
		if rec.Round == round && rec.SHA != "" {
			return rec.SHA, true, nil
		}
	}
	head, err := s.D.Git.Run(ctx, s.root(), "rev-parse", "--verify", s.branch(f)+"^{commit}")
	if err != nil {
		return "", false, fmt.Errorf("find the branch's head: %w", err)
	}
	return head, false, nil
}

func (s *Stage) branch(f *job.Job) string {
	if f.Branch != "" {
		return f.Branch
	}
	return dispatch.JobPlanFor(s.cfg(), f).Branch
}

func (s *Stage) jobWorktree(f *job.Job) string {
	if f.Worktree != "" {
		return f.Worktree
	}
	return dispatch.JobPlanFor(s.cfg(), f).Worktree
}

// stepReviewer takes reviewer r's step in round: start it, or skip it when it doesn't apply to the
// files changed gives, wait for it, or collect its findings. done reports that it has reported,
// failed or been skipped.
func (s *Stage) stepReviewer(ctx context.Context, f *job.Job, round int, sha string, r config.Reviewer, changed func() []string) (note string, done bool, err error) {
	data := s.data()
	rec, err := LoadRecord(data, f.Serial, r.Name)
	if err != nil {
		return "", false, err
	}
	start := func(rec Record) (string, error) {
		var err error
		if rec.Config, err = reviewerConfig(r); err != nil {
			return "", err
		}
		return s.start(ctx, f, r.Name, "reviewer "+r.Name, r.Command, rec, func(facts Facts) (string, error) {
			focus, err := Focus(r)
			if err != nil {
				return "", err
			}
			return RenderReviewer(FrameData{
				Facts: facts, Reviewer: r.Name, Focus: focus, Blocking: r.Blocking,
				Verdicts: s.verdicts(f), Findings: FindingsPath(data, f.Serial, r.Name),
			})
		})
	}
	if rec.Round != round || rec.State == "" {
		// A reviewer waiting for a slot this round was already found to apply.
		if waiting := rec.Round == round && rec.Waiting != ""; !waiting && !applies(r, changed) {
			return "reviewer " + r.Name + " skipped: no change matches when", true,
				saveRecord(data, f.Serial, r.Name, Record{Round: round, SHA: sha, State: Skipped})
		}
		if held, err := s.held(); err != nil || held {
			return "", false, err
		}
		note, err := s.begin(f, r.Name, rec.next(round, sha), start)
		return note, false, err
	}
	if rec.State != Running {
		return "", true, nil
	}
	if finished, err := s.finished(ctx, rec); err != nil || !finished {
		return "", false, err
	}
	fs, ferr := ReadFindings(FindingsPath(data, f.Serial, r.Name), r.Blocking)
	if ferr != nil {
		wait, bricked, err := s.interrupted(ctx, f, hc.RoleReviewer, r.Name, rec)
		if err != nil || wait {
			return "", false, err
		}
		if bricked {
			note, err := s.replace(f, r.Name, rec, start)
			return note, false, err
		}
	}
	if err := s.clear(ctx, f, r.Name, rec); err != nil {
		return "", false, err
	}
	if ferr != nil {
		problem := Problem("findings", ferr)
		if rec.Retries == 0 {
			note, err := start(Record{Round: round, SHA: sha, Retries: 1, Problem: problem})
			return fmt.Sprintf("%s: %s; retrying with %s", r.Name, problem, note), false, err
		}
		fs = Findings{Reviewer: r.Name, Findings: []Finding{}, Problem: problem}
		rec.State, rec.Problem = GaveUp, problem
		note = fmt.Sprintf("%s: reviewer gave no usable findings twice: %s", r.Name, problem)
	} else {
		fs.Reviewer = r.Name
		rec.State, rec.Problem = Done, ""
	}
	if err := writeJSON(RoundPath(data, f.Serial, r.Name, round), fs); err != nil {
		return "", false, fmt.Errorf("save round %d's findings: %w", round, err)
	}
	if s.cfg().Review.Isolate {
		if teardown, err := s.D.RemoveReviewWorktree(ctx, f, rec.Worktree); err != nil {
			return note, false, err
		} else if teardown != "" {
			note = join(note, r.Name+": "+teardown)
		}
	}
	rec.Terminal, rec.Tab, rec.Space, rec.Turn = "", "", "", 0
	return note, true, saveRecord(data, f.Serial, r.Name, rec)
}

// stepJudge takes the judge's step in round, once every reviewer has reported, failed or been
// skipped: start it, wait for it, or collect its report and act on it. With every reviewer skipped
// there is nothing to judge: it approves the round itself (approveSkipped).
func (s *Stage) stepJudge(ctx context.Context, f *job.Job, round int, sha string, reviewers []config.Reviewer, rec Record) (string, error) {
	data := s.data()
	blocking := map[string]bool{}
	var statuses []ReviewerStatus
	var judged []JudgeReviewer
	var configs []string
	for _, r := range reviewers {
		rr, err := LoadRecord(data, f.Serial, r.Name)
		if err != nil {
			return "", err
		}
		blocking[r.Name] = r.Blocking
		if rr.State == Skipped {
			statuses = append(statuses, ReviewerStatus{Name: r.Name, Status: Skipped})
			continue
		}
		st := ReviewerStatus{Name: r.Name, Status: Reported}
		jr := JudgeReviewer{Name: r.Name, Blocking: r.Blocking, Findings: RoundPath(data, f.Serial, r.Name, round)}
		if rr.State == GaveUp {
			st.Status, st.Problem = Failed, rr.Problem
			jr.Findings, jr.Failed, jr.Problem = "", true, rr.Problem
		}
		statuses = append(statuses, st)
		judged = append(judged, jr)
		// A record from before fingerprints counts as launched under the current config.
		if rr.Config == "" {
			if rr.Config, err = reviewerConfig(r); err != nil {
				return "", err
			}
		}
		configs = append(configs, rr.Config)
	}
	if notStarted := rec.Round != round || rec.State == ""; notStarted && len(judged) == 0 {
		return "", s.approveSkipped(ctx, f, round, sha, statuses)
	}
	start := func(rec Record) (string, error) {
		rec.Config = judgeConfig(s.cfg().JudgeCommand())
		return s.start(ctx, f, Judge, "judge", s.cfg().JudgeCommand(), rec, func(facts Facts) (string, error) {
			return RenderJudge(JudgeData{Facts: facts, Reviewers: judged, Report: FindingsPath(data, f.Serial, Judge)})
		})
	}
	if rec.Round != round || rec.State == "" {
		if held, err := s.held(); err != nil || held {
			return "", err
		}
		return s.begin(f, Judge, rec.next(round, sha), start)
	}
	if finished, err := s.finished(ctx, rec); err != nil || !finished {
		return "", err
	}
	rep, rerr := ReadReport(FindingsPath(data, f.Serial, Judge), blocking)
	if rerr != nil {
		wait, bricked, err := s.interrupted(ctx, f, hc.RoleJudge, Judge, rec)
		if err != nil || wait {
			return "", err
		}
		if bricked {
			return s.replace(f, Judge, rec, start)
		}
	}
	if err := s.clear(ctx, f, Judge, rec); err != nil {
		return "", err
	}
	config := combineConfig(or(rec.Config, judgeConfig(s.cfg().JudgeCommand())), configs)
	if rerr != nil {
		problem := Problem("report", rerr)
		if rec.Retries == 0 {
			note, err := start(Record{Round: round, SHA: sha, Retries: 1, Problem: problem})
			return fmt.Sprintf("judge: %s; retrying with %s", problem, note), err
		}
		failed := Report{SHA: sha, Round: round, Reviewers: statuses, Findings: []Finding{}, Config: config, Problem: problem}
		if err := writeJSON(RoundPath(data, f.Serial, Judge, round), failed); err != nil {
			return "", err
		}
		rec.State, rec.Problem, rec.Terminal, rec.Tab, rec.Space = GaveUp, problem, "", "", ""
		if err := saveRecord(data, f.Serial, Judge, rec); err != nil {
			return "", err
		}
		return "", s.finish(ctx, f, ticket.Failed, "review: the judge gave no usable report twice: "+problem)
	}
	rep.SHA, rep.Round, rep.Reviewers, rep.Config = sha, round, statuses, config
	if err := writeJSON(RoundPath(data, f.Serial, Judge, round), rep); err != nil {
		return "", fmt.Errorf("save round %d's report: %w", round, err)
	}
	if err := writeJSON(ReportPath(data, f.Serial), rep); err != nil {
		return "", err
	}
	rec.State, rec.Problem, rec.Terminal, rec.Tab, rec.Space = Done, "", "", "", ""
	if err := saveRecord(data, f.Serial, Judge, rec); err != nil {
		return "", err
	}
	evs, err := events.Read(data)
	if err != nil {
		return "", err
	}
	return "", s.act(ctx, f, round, evs, rec)
}

// approveSkipped approves round, reviewing sha, with no judge: every reviewer was skipped
// (statuses). It writes the round's report itself and moves job f to merging.
func (s *Stage) approveSkipped(ctx context.Context, f *job.Job, round int, sha string, statuses []ReviewerStatus) error {
	config, err := currentConfig(s.cfg(), nil)
	if err != nil {
		return err
	}
	rep := Report{Verdict: Approved, SHA: sha, Round: round, Reviewers: statuses, Findings: []Finding{}, Config: config}
	for _, path := range []string{RoundPath(s.data(), f.Serial, Judge, round), ReportPath(s.data(), f.Serial)} {
		if err := writeJSON(path, rep); err != nil {
			return fmt.Errorf("save round %d's report: %w", round, err)
		}
	}
	return s.finish(ctx, f, ticket.Merging, "review: no reviewer applies")
}

// act moves job f on its round's report: approved → merging; changes_requested → in-progress with
// the findings sent to its worker (once: rec, the judge's record, remembers), or failed past
// max_review_rounds.
func (s *Stage) act(ctx context.Context, f *job.Job, round int, evs []events.Event, rec Record) error {
	data := s.data()
	rep, ok, err := LoadReport(data, f.Serial)
	switch {
	case err != nil:
		return err
	case !ok || rep.Round != round:
		return fmt.Errorf("round %d's report is missing from %s", round, ReportPath(data, f.Serial))
	}
	if rep.Verdict == Approved {
		return s.finish(ctx, f, ticket.Merging, "approved: "+Summary(rep))
	}
	path := ReportPath(data, f.Serial)
	blocking := rep.With(Blocking)
	ids := make([]string, len(blocking))
	for i, b := range blocking {
		ids[i] = b.ID + " " + b.Title
	}
	n, limit := SentBack(evs, f.Serial), s.cfg().MaxReviewRounds
	if n >= limit {
		return s.finish(ctx, f, ticket.Failed, fmt.Sprintf("changes requested after %d review round%s sent back (max_review_rounds %d): %s; see %s",
			n, plural(n), limit, strings.Join(ids, "; "), path))
	}
	detail := fmt.Sprintf("changes requested, review round %d (%d/%d sent back): %s", round, n+1, limit, strings.Join(ids, "; "))
	if !rec.Sent {
		text := Feedback(n+1, limit, path, rep)
		told, err := s.sendFeedback(ctx, f, text)
		if err != nil {
			return err
		}
		switch told {
		case dispatch.Parked:
			// The goal is held: the worker hears of it once the goal is active again.
			if err := ticket.SaveFeedback(data, ticket.JobID(f.Serial), text); err != nil {
				return err
			}
			detail += "; " + dispatch.ParkedDetail(f.Goal, "findings")
		case dispatch.Gone:
			// The reconciler replaces the worker; its successor gets the findings in its first prompt.
			if err := ticket.SaveFeedback(data, ticket.JobID(f.Serial), text); err != nil {
				return err
			}
			detail += "; worker " + f.Worker + " is gone, findings saved for the next worker"
		case dispatch.Queued:
			detail += "; " + dispatch.QueuedDetail(f.Worker, "findings")
		}
		rec.Sent = true
		if err := saveRecord(data, f.Serial, Judge, rec); err != nil {
			return err
		}
	}
	return s.finish(ctx, f, ticket.InProgress, detail)
}

// Summary sums up a report for an event's detail: its findings by severity and its failed
// reviewers.
func Summary(rep Report) string {
	var parts []string
	for _, sev := range []string{Blocking, Advisory, PreExisting, Rejected} {
		if n := len(rep.With(sev)); n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, sev))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "no findings")
	}
	out := strings.Join(parts, ", ")
	if failed := rep.FailedReviewers(); len(failed) > 0 {
		names := make([]string, len(failed))
		for i, f := range failed {
			names[i] = f.Name
		}
		out += "; failed: " + strings.Join(names, ", ")
	}
	if rep.Kept != "" {
		out = "approval kept from " + rep.Kept
	}
	return out
}

// Feedback is the message a job's worker gets when review requests changes: send-back n of
// limit, the report's path, then the blocking findings and the advisory ones, marked optional.
func Feedback(n, limit int, path string, rep Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "rotor: code review requested changes (send-back %d/%d). The report is %s. Fix each blocking "+
		"finding below; the advisory ones are optional, fix those you agree with. Commit each fix with the `%s` "+
		"trailer of the ticket it belongs to (the bare serial when the job has no tickets), verify, update "+
		"$ROTOR_RESULT and run `rotor job submit` again: the job is graded and reviewed again in full.",
		n, limit, path, job.TrailerKey)
	section := func(heading string, fs []Finding) {
		if len(fs) == 0 {
			return
		}
		b.WriteString("\n\n## " + heading)
		for _, f := range fs {
			fmt.Fprintf(&b, "\n\n### %s: %s (%s", f.ID, f.Title, or(f.Reviewer, "review"))
			if w := f.Where(); w != "" {
				b.WriteString(", " + w)
			}
			b.WriteString(")")
			for _, line := range []struct{ label, text string }{
				{"", f.Detail}, {"Evidence: ", f.Evidence}, {"Fix: ", f.Fix}, {"Note: ", f.Reason},
			} {
				if t := strings.TrimSpace(line.text); t != "" {
					b.WriteString("\n\n" + line.label + t)
				}
			}
		}
	}
	section("Blocking", rep.With(Blocking))
	section("Optional (advisory)", rep.With(Advisory))
	return b.String()
}

// sendFeedback tells job f's worker text (dispatch.TellJob): typed when it is idle, queued in
// its inbox when it is busy. It reports dispatch.Gone when the worker is gone (finished or
// removed) or there is none, and dispatch.Parked, sending nothing, while f's goal is held.
func (s *Stage) sendFeedback(ctx context.Context, f *job.Job, text string) (dispatch.Told, error) {
	told, err := dispatch.TellJob(ctx, s.D.Core, s.data(), f, text)
	if err != nil {
		return "", fmt.Errorf("send the findings to worker %s: %w", f.Worker, err)
	}
	return told, nil
}

// finish moves job f out of review to status to, after removing what review left of it: its
// review terminals and worktrees. Then it forgets the round's records and live output; the
// report and the round files stay.
func (s *Stage) finish(ctx context.Context, f *job.Job, to ticket.Status, detail string) error {
	data := s.data()
	notes, err := s.cleanup(ctx, f)
	if err != nil {
		return err
	}
	if len(notes) > 0 {
		detail += "; " + strings.Join(notes, "; ")
	}
	if _, _, err := job.Transition(data, job.Request{
		Serial: f.Serial, From: ticket.Review, To: to, Actor: ticket.Rotor, Detail: detail,
	}); err != nil {
		return err
	}
	return s.forget(f)
}

// Stop removes what review left of job f once it left review some other way (rotor job waive):
// it closes its review terminals, removes its review worktrees, then forgets the round's records
// and live output, as finish does around its transition. It returns a note per failed teardown.
// Run it on app.Rollback: the job has already moved.
func (s *Stage) Stop(ctx context.Context, f *job.Job) ([]string, error) {
	s, err := s.forJob(f)
	if err != nil {
		return nil, err
	}
	notes, err := s.cleanup(ctx, f)
	if err != nil {
		return notes, err
	}
	return notes, s.forget(f)
}

// forget removes job f's review records and live output; the report and the round files stay.
func (s *Stage) forget(f *job.Job) error {
	var errs []error
	for _, dir := range []string{RecordDir, FindingsDir} {
		matches, err := filepath.Glob(filepath.Join(s.data(), dir, job.FormatSerial(f.Serial)+"-*.json"))
		errs = append(errs, err)
		for _, m := range matches {
			errs = append(errs, removeFile(m))
		}
	}
	return errors.Join(errs...)
}

// cleanup closes job f's review terminals and removes its review worktrees, returning a note per
// failed teardown.
func (s *Stage) cleanup(ctx context.Context, f *job.Job) ([]string, error) {
	terms, err := hc.ListJob(ctx, s.D.Core, hc.ListParams{All: true, Labels: map[string]string{hc.LabelProject: s.cfg().Project}}, f.ID())
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, term := range terms {
		if role := term.Label(hc.LabelRole); role == hc.RoleReviewer || role == hc.RoleJudge {
			errs = append(errs, app.CloseTerminalTab(ctx, s.D.App, s.D.Core, term.Address, term.Label(app.LabelTab)))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	paths, err := s.D.Git.Worktrees(ctx, s.root())
	if err != nil {
		return nil, err
	}
	var notes []string
	for _, p := range dispatch.ReviewWorktrees(s.cfg(), f.Serial, paths) {
		note, err := s.D.RemoveReviewWorktree(ctx, f, p)
		if err != nil {
			return nil, err
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	return notes, nil
}

// start starts agent name (a reviewer, or Judge) of job f for rec's round: it makes the agent's
// review worktree at rec.SHA, renders its prompt from the round's facts and launches it. what
// names it in the returned note: "<what> <address>, session <id>".
func (s *Stage) start(ctx context.Context, f *job.Job, name, what string, argv []string, rec Record, prompt func(Facts) (string, error)) (string, error) {
	cfg := s.cfg()
	path := dispatch.ReviewWorktree(cfg, f.Serial, name)
	old, err := LoadRecord(s.data(), f.Serial, name)
	if err != nil {
		return "", err
	}
	// An agent that waited for a slot this round has no worktree to clear.
	if waited := old.Round == rec.Round && old.Waiting != ""; cfg.Review.Isolate && !waited {
		// A retry, or a launch a restart cut short, starts from a clean worktree.
		if _, err := s.D.RemoveReviewWorktree(ctx, f, path); err != nil {
			return "", err
		}
	}
	if err := s.D.AddReviewWorktree(ctx, f, path, rec.SHA); err != nil {
		if errors.Is(err, slot.ErrNone) {
			return s.waitSlot(f, name, what, rec)
		}
		return "", fmt.Errorf("%s: %w", name, err)
	}
	undo := func(err error) (string, error) {
		if !cfg.Review.Isolate {
			return "", err
		}
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		_, rerr := s.D.RemoveReviewWorktree(cleanup, f, path)
		return "", errors.Join(err, rerr)
	}
	facts, err := s.facts(ctx, f, rec.Round, rec.SHA, path, rec.Problem)
	if err != nil {
		return undo(err)
	}
	text, err := prompt(facts)
	if err != nil {
		return undo(err)
	}
	rec.Worktree, rec.State = path, Running
	addr, err := s.launch(ctx, f, name, argv, text, rec)
	if err != nil {
		return undo(fmt.Errorf("%s: %w", name, err))
	}
	r, err := LoadRecord(s.data(), f.Serial, name)
	if err != nil {
		return "", err
	}
	return what + " " + addr + dispatch.SessionDetail(r.Session), nil
}

// waitSlot records that agent name of job f, about to start as rec, waits for a free slot: its
// record keeps the round, retries and problem with the wait and no State, so the next step starts
// it again. The record is written, and a note returned, only when the wait is new.
func (s *Stage) waitSlot(f *job.Job, name, what string, rec Record) (string, error) {
	rec.SHA, rec.State, rec.Config = "", "", ""
	rec.Waiting = "no free slot in " + s.cfg().Slots.String()
	old, err := LoadRecord(s.data(), f.Serial, name)
	if err != nil {
		return "", err
	}
	if old == rec {
		return "", nil
	}
	if err := saveRecord(s.data(), f.Serial, name, rec); err != nil {
		return "", err
	}
	return what + " waits: " + rec.Waiting, nil
}

// Tab is the name of the tab agent name of job serial runs in: r-<NNNNN>-<name> for a
// reviewer, j-<NNNNN> for the judge.
func Tab(serial int, name string) string {
	if name == Judge {
		return "j-" + job.FormatSerial(serial)
	}
	return "r-" + job.FormatSerial(serial) + "-" + name
}

// launch clears any agent name of job f left over, removes its stale output, starts it in a tab of
// its own in rec.Worktree, waits for it to boot, sends its prompt and records it. It returns the
// agent's address.
func (s *Stage) launch(ctx context.Context, f *job.Job, name string, argv []string, prompt string, rec Record) (string, error) {
	root := s.root()
	data := s.data()
	old, err := LoadRecord(data, f.Serial, name)
	if err != nil {
		return "", err
	}
	if err := s.clear(ctx, f, name, old); err != nil {
		return "", err
	}
	out := FindingsPath(data, f.Serial, name)
	if err := removeFile(out); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	space, _, err := s.D.Space(ctx)
	if err != nil {
		return "", err
	}
	role := hc.RoleReviewer
	if name == Judge {
		role = hc.RoleJudge
	}
	labels := map[string]string{
		hc.LabelProject: s.cfg().Project, hc.LabelRole: role, hc.LabelJob: f.ID(), hc.LabelReviewer: name,
	}
	argv, session := dispatch.ExpandSession(argv)
	term, tab, err := app.OpenTerminalTab(ctx, s.D.App, s.D.Core, space, Tab(f.Serial, name), hc.RunParams{
		Argv: argv,
		Cwd:  rec.Worktree,
		Env: dispatch.SlotEnv(dispatch.AgentEnv(map[string]string{
			dispatch.EnvRoot: root, EnvFindings: out, grade.EnvGrading: f.ID(),
		}), data, rec.Worktree),
		Labels: labels,
	}, app.ShowTimeout(s.D.ShowTimeout), app.ShowPoll(s.D.Poll))
	if err != nil {
		return "", fmt.Errorf("start %s: %w", name, err)
	}
	undo := func(err error) (string, error) {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		return "", errors.Join(err, app.CloseTerminalTab(cleanup, s.D.App, s.D.Core, term.Address, tab.ID))
	}
	rec.Terminal, rec.Space, rec.Tab, rec.Session = term.Address, space, tab.ID, session
	if err := s.D.Boot(ctx, term.Address); err != nil {
		return undo(fmt.Errorf("%s %s: %w", name, term.Address, err))
	}
	sent, err := hc.SendWhenReady(ctx, s.D.Core, hc.SendParams{Terminal: term.Address, Text: prompt})
	if err == nil && sent.Outcome != hc.SendDelivered {
		err = fmt.Errorf("it is %s", sent)
	}
	if err != nil {
		return undo(fmt.Errorf("%s %s: send prompt: %w", name, term.Address, err))
	}
	rec.Turn = sent.Result.Turn
	if tab.ID == "" {
		rec.Space = ""
	}
	if err := saveRecord(data, f.Serial, name, rec); err != nil {
		return undo(err)
	}
	return term.Address, nil
}

// clear closes the agent in rec and any other terminal of job f labelled as agent name, with
// their tabs.
func (s *Stage) clear(ctx context.Context, f *job.Job, name string, rec Record) error {
	terms, err := hc.ListJob(ctx, s.D.Core, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: s.cfg().Project, hc.LabelReviewer: name,
	}}, f.ID())
	if err != nil {
		return err
	}
	tabOf := map[string]string{}
	if rec.Terminal != "" {
		tabOf[rec.Terminal] = rec.Tab
	}
	for _, term := range terms {
		if tab := term.Label(app.LabelTab); tab != "" || tabOf[term.Address] == "" {
			tabOf[term.Address] = tab
		}
	}
	var errs []error
	for _, addr := range slices.Sorted(maps.Keys(tabOf)) {
		errs = append(errs, app.CloseTerminalTab(ctx, s.D.App, s.D.Core, addr, tabOf[addr]))
	}
	return errors.Join(errs...)
}

// held reports whether the account hold (internal/limit) stops an agent starting now.
func (s *Stage) held() (bool, error) {
	_, held, err := limit.Held(s.data(), time.Now())
	return held, err
}

// interrupted applies the account hold's rule (limit.Interrupted) to reviewer name (or the judge,
// role telling which) of job f in rec, which finished its turn with no usable output: wait leaves
// it as it is, bricked replaces it.
func (s *Stage) interrupted(ctx context.Context, f *job.Job, role, name string, rec Record) (wait, bricked bool, err error) {
	a := limit.Agent{Terminal: rec.Terminal, Role: role, Job: f.ID(), Subject: name, Session: rec.Session}
	idle := false
	if rec.Terminal != "" {
		term, err := s.D.Core.Get(ctx, rec.Terminal)
		switch {
		case hc.IsKind(err, hc.KindNotFound):
		case err != nil:
			return false, false, err
		default:
			idle, a.Turn = term.Live() && term.LiveState().Phase == hc.PhaseIdle, term.Turn
		}
	}
	return limit.Interrupted(s.data(), a, idle, rec.Retries, limit.BackoffFor(s.cfg()), time.Now())
}

// replace starts another agent name of job f in rec's place, for the same round with the same
// retries, once rec's session can't carry on after the account hold: the bricked turn isn't
// counted (start's launch closes the old one). The new agent is watched in its place
// (limit.Replaced). The note names both sessions.
func (s *Stage) replace(f *job.Job, name string, rec Record, start func(Record) (string, error)) (string, error) {
	return s.begin(f, name, Record{Round: rec.Round, SHA: rec.SHA, Retries: rec.Retries, Problem: rec.Problem,
		Replaces: rec.Terminal, ReplacesSession: rec.Session}, start)
}

// begin starts agent name of job f with record n. When n replaces a bricked agent (n.Replaces)
// the start goes through limit.Replaced, also when an earlier start of it waited for a slot; a
// start that waits again keeps n.Replaces on its record for the next.
func (s *Stage) begin(f *job.Job, name string, n Record, start func(Record) (string, error)) (string, error) {
	note, err := start(n)
	if err != nil || n.Replaces == "" {
		return note, err
	}
	next, err := LoadRecord(s.data(), f.Serial, name)
	if err != nil || next.Waiting != "" || next.Terminal == "" {
		return note, err
	}
	if err := limit.Replaced(s.data(), n.Replaces, next.Terminal, next.Session, next.Turn); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s: %s (session %s) can't carry on after the usage limit; replaced by %s", name, n.Replaces, n.ReplacesSession, note), nil
}

// finished reports whether the agent in rec is done with its turn: gone, exited, errored, or idle
// since its prompt went in. A stale idle (its turn not past the prompt's) is not finished.
func (s *Stage) finished(ctx context.Context, rec Record) (bool, error) {
	if rec.Terminal == "" {
		return true, nil
	}
	term, err := s.D.Core.Get(ctx, rec.Terminal)
	switch {
	case hc.IsKind(err, hc.KindNotFound):
		return true, nil
	case err != nil:
		return false, err
	case grade.Busy(term):
		return false, nil
	case term.Live() && term.LiveState().Phase == hc.PhaseIdle && term.Turn <= rec.Turn:
		return false, nil
	}
	return true, nil
}

// facts are what the prompts of round's agents say about job f, for an agent reviewing sha in
// worktree; problem is a retry's.
func (s *Stage) facts(ctx context.Context, f *job.Job, round int, sha, worktree, problem string) (Facts, error) {
	root := s.root()
	data := s.data()
	base, err := s.base(ctx)
	if err != nil {
		return Facts{}, err
	}
	mergeBase, err := s.D.Git.Run(ctx, root, "merge-base", base, sha)
	if err != nil {
		return Facts{}, fmt.Errorf("find the merge-base with %s: %w", base, err)
	}
	facts := Facts{
		Job: f.ID(), Title: f.Title(), Round: round, SpecPath: f.Path,
		Worktree: worktree, JobWorktree: s.jobWorktree(f), SHA: sha, Base: base, MergeBase: mergeBase,
		Instructions: Instructions(worktree), Problem: problem, Repo: dispatch.PromptRepo(s.cfg()),
	}
	for _, t := range f.Tickets {
		facts.Tickets = append(facts.Tickets, Ticket{ID: t.ID.String(), Title: t.Title, Path: t.Path})
	}
	if prev := RoundPath(data, f.Serial, Judge, round-1); round > 1 && exists(prev) {
		facts.Previous = prev
	}
	return facts, nil
}

// verdicts are the round files of job f's last grading round's verdicts that exist.
func (s *Stage) verdicts(f *job.Job) []string {
	data := s.data()
	round, err := grade.Round(data, ticket.JobID(f.Serial))
	if err != nil {
		return nil
	}
	var out []string
	for _, id := range grade.Subjects(f) {
		if p := grade.RoundVerdictPath(data, id, round); exists(p) {
			out = append(out, p)
		}
	}
	return out
}

// base is the branch the job merges into: the Dispatcher's Base, else the branch the main
// checkout has out.
func (s *Stage) base(ctx context.Context) (string, error) {
	if s.D.Base != "" {
		return s.D.Base, nil
	}
	out, err := s.D.Git.Run(ctx, s.root(), "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("find the base branch: %w", err)
	}
	return strings.TrimSpace(out), nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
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

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
