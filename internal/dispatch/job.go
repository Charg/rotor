package dispatch

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/ticket"
)

// EnvJob names the one job a job's worker may act on. Its presence marks the caller as that
// job's worker.
const EnvJob = "ROTOR_JOB"

// prompts are the built-in worker prompt templates: frame.md, the part every kind shares, and
// <kind>.md, each kind's section, which defines the templates "work" (steps 1-3), "finished" (when
// to verify) and "result" (what the result holds), and may override the frame's blocks
// "conventions" (step 4), "verify" (step 5) and "after". A kind with no section of its own uses
// feature.md.
//
//go:embed prompts/*.md
var prompts embed.FS

// JobPlanFor returns where job f's worker lives under cfg. Its ID is the job's
// ticket.JobID. The branch is the one recorded on the spec (f.Branch) when there is one, so a
// branch never changes once a job has been dispatched; else rotor/<NNNNN>-<key>-<slug>, <key>
// being the job's tracker key (branchKey), or rotor/<NNNNN>-<slug> with none.
func JobPlanFor(cfg config.Config, f *job.Job) Plan {
	key := f.ID()
	branch := "rotor/" + key + "-" + f.Slug
	if k := branchKey(f); k != "" {
		branch = "rotor/" + key + "-" + k + "-" + f.Slug
	}
	return Plan{
		ID:       ticket.JobID(f.Serial),
		Name:     cfg.Project + "-" + key,
		Branch:   or(f.Branch, branch),
		Worktree: filepath.Join(cfg.WorktreeDir(), key),
		Tab:      "f-" + key,
	}
}

// branchKey is the tracker key job f's branch names: its first closes entry that is a key (not a
// URL, job.IsRefURL), else its first refs entry that is; "" when there is none, or when that key
// isn't safe in a git ref component (safeRefComponent), so that trackers' GitHub integrations
// (Jira's development panel, Linear) link the branch to the issue.
func branchKey(f *job.Job) string {
	for _, refs := range [][]string{f.Closes, f.Refs} {
		for _, r := range refs {
			if job.IsRefURL(r) {
				continue
			}
			if !safeRefComponent(r) {
				return ""
			}
			return r
		}
	}
	return ""
}

// refComponentRe is what a key may hold to go in a branch name.
var refComponentRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// safeRefComponent reports whether s can go in a branch name as it is: letters, digits, ".", "_"
// and "-", not starting with "." or "-", with no ".." and no trailing ".lock".
func safeRefComponent(s string) bool {
	return refComponentRe.MatchString(s) && !strings.Contains(s, "..") && !strings.HasSuffix(s, ".lock")
}

// PromptTicket is one ticket in a job worker's prompt.
type PromptTicket struct {
	ID    string // 00003/02
	Title string
	Path  string
}

// JobPromptData is what the job worker prompt uses.
type JobPromptData struct {
	// Kind is the job's playbook kind ("feature", "bug", "chore", "spike"); it chooses the prompt's kind section.
	Kind     string
	ID       string // 00003
	Title    string
	SpecPath string
	Branch   string
	Worktree string
	Root     string
	Result   string // $ROTOR_RESULT
	// Prototypes is where a done spike's changed files are kept (job.PrototypesPath).
	Prototypes string
	Verify     []string
	Project    string
	// Repo is the job's repo, named only in a project of several repos ("" otherwise).
	Repo       string
	Redispatch bool
	// Retry is set for a resumed retry (ResumeJob): why and where the job failed.
	Retry *PromptRetry
	// Tickets are the tickets still to do, in blocked_by order; Done are the done ones.
	Tickets, Done []PromptTicket
	// MergesAfter are the jobs in the job's merges_after: its PR doesn't merge before they are
	// done, and its checks may fail until then.
	MergesAfter []PromptDependency
}

// PromptDependency is a job in a worker's job's merges_after, as its prompt names it.
type PromptDependency struct {
	ID     string // 00012
	Title  string
	Status string
	// Repo is the job's repo, named only in a project of several repos ("" otherwise).
	Repo   string
	Branch string
	// PR is the job's open PR, "" when it has none.
	PR string
}

// RenderJobPrompt renders the job worker prompt: the template file at override (relative to
// root) when set and the kind's playbook takes overrides (job.Playbook.PromptOverride), else
// the built-in frame with the kind's section (prompts). An empty Kind is a feature.
func RenderJobPrompt(root, override string, data JobPromptData) (string, error) {
	const what = "worker prompt"
	p, _ := job.PlaybookFor(data.Kind)
	if override != "" && p.PromptOverride {
		return RenderTemplate(what, "", "", root, override, data)
	}
	section := "prompts/" + p.Kind + ".md"
	if _, err := fs.Stat(prompts, section); err != nil {
		section = "prompts/" + job.KindFeature + ".md"
	}
	tmpl, err := template.New("frame.md").Option("missingkey=error").ParseFS(prompts, "prompts/frame.md", section)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return execute(what, tmpl, data)
}

// RenderTemplate renders a prompt template with data: the file at override (relative to root) when
// set, else text, the built-in template called name. what names the prompt in errors.
func RenderTemplate(what, name, text, root, override string, data any) (string, error) {
	if override != "" {
		path := override
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("%s: %w", what, err)
		}
		text, name = string(b), path
	}
	tmpl, err := template.New(name).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return execute(what, tmpl, data)
}

func execute(what string, tmpl *template.Template, data any) (string, error) {
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return strings.TrimSpace(b.String()), nil
}

// JobWorkerSettings returns the settings for job serial's worker on branch in worktree
// (workerSettings): it may check off the job's tickets and ask about or submit the job.
func JobWorkerSettings(serial int, branch, worktree string, verify []string) Settings {
	id := job.FormatSerial(serial)
	return workerSettings(branch, worktree, verify, fmt.Sprintf(
		"rotor ticket done for the tickets of job %s, and rotor job submit and rotor job ask for job %s.", id, id))
}

// DispatchJob starts a worker on a ready job whose blocking jobs are all done: one
// worktree, one branch and one terminal for the whole job. It moves the job to in-progress.
// Any failure undoes the steps before it and leaves the job ready.
func (d *Dispatcher) DispatchJob(ctx context.Context, serial int) (Result, error) {
	return d.startJob(ctx, serial, start{})
}

// RedispatchJob starts a new worker on an in-progress job whose worker died, on the same
// branch and worktree, with the tickets already done listed in its prompt. It removes the dead
// worker's terminals and tabs, keeps the worktree (re-adding it on the branch if it was removed),
// logs an event whose detail starts with RedispatchDetail and leaves the job in progress; a
// failure undoes the new worker and leaves the job as it was.
func (d *Dispatcher) RedispatchJob(ctx context.Context, serial int, reason string) (Result, error) {
	return d.startJob(ctx, serial, start{mode: modeRedispatch, reason: or(reason, "worker died")})
}

// ResumeJob starts a worker on a retried job (a ready job whose last move into ready came from
// failed) on its recorded branch and worktree, rather than cutting a fresh branch. It closes every
// terminal of the job (worker, graders, reviewers and judge, live ones included; never a shaping
// session), removes its review worktrees, keeps the branch and worktree (re-adding the worktree on
// the branch if it is gone) and moves the job ready → in-progress with a detail starting with
// ResumeDetail. The worker's first prompt carries the retry note (PromptRetry): the stage the job
// failed at and why, the spec's ## Comments, report (the review report's path, review.ReportPath)
// when it failed at review, and the pending grader feedback and answer, cleared only once
// delivered. When the branch is gone it is a fresh DispatchJob.
func (d *Dispatcher) ResumeJob(ctx context.Context, serial int, report string) (Result, error) {
	return d.startJob(ctx, serial, start{mode: modeResume, report: report})
}

// startMode is how startJob starts a worker.
type startMode int

const (
	// modeFresh cuts a fresh branch and worktree for a ready job.
	modeFresh startMode = iota
	// modeRedispatch replaces an in-progress job's dead worker.
	modeRedispatch
	// modeResume carries on a retried ready job on its branch and worktree.
	modeResume
	// modeReplace replaces an in-progress job's live worker whose session a usage limit bricked.
	modeReplace
)

// start is what startJob is asked to do.
type start struct {
	mode startMode
	// reason is why a redispatch replaces the worker.
	reason string
	// report is the review report's path, named in a resumed job's prompt when it failed at review.
	report string
}

// ResumeDetail starts the detail of a resumed retry's ready → in-progress transition.
const ResumeDetail = "resume"

func (d *Dispatcher) startJob(ctx context.Context, serial int, how start) (res Result, err error) {
	data := d.data()
	f, err := job.Find(data, serial)
	if err != nil {
		return Result{}, err
	}
	if d, err = d.ForJob(f); err != nil {
		return Result{}, err
	}
	root := d.root()
	if !f.Playbook().Dispatched {
		return Result{}, fmt.Errorf("job %s is the concern inbox: it is never dispatched", f.ID())
	}
	want := ticket.Ready
	inProgress := how.mode == modeRedispatch || how.mode == modeReplace
	if inProgress {
		want = ticket.InProgress
	}
	if f.Status != want {
		return Result{}, fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, want)
	}
	plan := JobPlanFor(d.Config, f)
	if !inProgress {
		if err := jobBlockersDone(data, f); err != nil {
			return Result{}, err
		}
		if err := d.autoMergeSafe(ctx); err != nil {
			return Result{}, err
		}
	}
	if how.mode == modeResume {
		// A retry whose branch is gone (reaped, or never cut) starts over.
		ok, err := d.Git.BranchExists(ctx, root, or(f.Branch, plan.Branch))
		if err != nil {
			return Result{}, err
		}
		if !ok {
			how.mode = modeFresh
		}
	}
	var retry *PromptRetry
	var cleared []string
	if how.mode != modeFresh {
		plan.Branch, plan.Worktree = or(f.Branch, plan.Branch), or(f.Worktree, plan.Worktree)
		// Before the terminals that tell whether an earlier start got the waiting answer out go.
		if err := d.settleCarryover(ctx, plan.ID, f.Worker); err != nil {
			return Result{}, fmt.Errorf("settle carried-over texts: %w", err)
		}
	}
	switch how.mode {
	case modeRedispatch:
		if err := d.clearWorkers(ctx, plan.ID, f.Worker, false); err != nil {
			return Result{}, fmt.Errorf("remove the dead worker: %w", err)
		}
	case modeReplace:
		// The bricked worker is live but idle, its session unusable: close it.
		if err := d.clearWorkers(ctx, plan.ID, f.Worker, true); err != nil {
			return Result{}, fmt.Errorf("close the bricked worker: %w", err)
		}
		retry = &PromptRetry{Interrupted: true}
	case modeResume:
		if retry, err = d.retryNote(f, how.report); err != nil {
			return Result{}, err
		}
		// The person's retry is the consent to close even a live worker.
		if err := d.clearWorkers(ctx, plan.ID, f.Worker, true); err != nil {
			return Result{}, fmt.Errorf("close the job's terminals: %w", err)
		}
		if cleared, err = d.clearReviews(ctx, f); err != nil {
			return Result{}, fmt.Errorf("remove the review worktrees: %w", err)
		}
		// A worktree whose directory is gone is re-added on the branch: git must forget it first.
		if err := d.Git.PruneWorktrees(ctx, root); err != nil {
			return Result{}, err
		}
	}
	reuse := how.mode != modeFresh
	res.Plan = plan

	var u undo
	step := "prompt"
	defer func() {
		if err == nil {
			return
		}
		// Undo on a context of its own: a dispatch cancelled because rotor is quitting must still
		// remove the worktree, branch and terminal it made.
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		err = &StepError{Step: step, Err: err, Undo: u.run(cleanup)}
	}()

	pd := d.jobPromptData(f, plan, how.mode == modeRedispatch)
	pd.Retry = retry
	prompt, err := RenderJobPrompt(root, d.Config.Worker.Prompt, pd)
	if err != nil {
		return res, err
	}
	// Revision feedback and an answer the dead (or failed) worker never got go to the new one.
	var feedback, waiting string
	if reuse {
		if feedback, err = ticket.PendingFeedback(data, plan.ID); err != nil {
			return res, err
		}
		if feedback != "" {
			note := LostFeedbackNote
			if how.mode == modeResume {
				note = RetryFeedbackNote
			}
			prompt += "\n\n" + note + "\n\n" + feedback
		}
		if waiting, err = ticket.PendingAnswer(data, plan.ID); err != nil {
			return res, err
		}
		if waiting != "" {
			prompt += "\n\n" + WaitingJobAnswerNote + "\n\n" + waiting
		}
	}
	env := map[string]string{
		EnvJob:    f.ID(),
		EnvRoot:   root,
		EnvResult: job.ResultPath(data, serial),
	}
	if f.Playbook().Deliverable == job.DeliverReport {
		dir := proposal.Dir(data, serial)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return res, fmt.Errorf("make the proposals directory: %w", err)
		}
		env[EnvProposals] = dir
	}
	err = d.launch(ctx, launch{
		reuse:    reuse,
		settings: JobWorkerSettings(serial, plan.Branch, plan.Worktree, d.Config.Verify),
		prompt:   prompt,
		env:      AgentEnv(env),
		// Record where the texts are going before they go, so a restart after the send doesn't
		// send them twice (settleCarryover). A failed start closes the worker, so they wait again.
		beforeSend: func(addr string) error {
			for _, carried := range []struct{ path, text string }{
				{ticket.FeedbackPath(data, plan.ID), feedback}, {ticket.AnswerPath(data, plan.ID), waiting},
			} {
				if carried.text == "" {
					continue
				}
				if err := ticket.MarkSending(carried.path, addr); err != nil {
					return err
				}
				u.push(func(context.Context) error { return ticket.UnmarkSending(carried.path) })
			}
			return nil
		},
	}, &res, &u, &step)
	if err != nil {
		return res, err
	}

	step = "transition"
	edit := func(f *job.Job) error {
		f.SetWorker(res.Terminal)
		f.SetBranch(plan.Branch)
		f.SetWorktree(plan.Worktree)
		return nil
	}
	clearCarried := func() error {
		if feedback != "" {
			if err := ticket.ClearFeedback(data, plan.ID); err != nil {
				return err
			}
		}
		if waiting != "" {
			return ticket.ClearAnswer(data, plan.ID)
		}
		return nil
	}
	switch how.mode {
	case modeRedispatch, modeReplace:
		prefix := RedispatchDetail
		if how.mode == modeReplace {
			prefix = ReplaceDetail
		}
		_, _, err = job.Update(data, serial, ticket.InProgress, ticket.Rotor,
			prefix+": "+how.reason+"; worker "+res.Terminal+SessionDetail(res.Session), edit)
		if err == nil {
			err = clearCarried()
		}
		return res, err
	case modeResume:
		detail := ResumeDetail + " on " + plan.Branch + "; worker " + res.Terminal + SessionDetail(res.Session)
		if len(cleared) > 0 {
			detail += "; " + strings.Join(cleared, "; ")
		}
		_, _, err = job.Transition(data, job.Request{
			Serial: serial, From: ticket.Ready, To: ticket.InProgress, Actor: ticket.Rotor, Detail: detail, Edit: edit,
		})
		if err == nil {
			err = clearCarried()
		}
		return res, err
	}
	_, _, err = job.Transition(data, job.Request{
		Serial: serial, From: ticket.Ready, To: ticket.InProgress, Actor: ticket.Rotor,
		Detail: "worker " + res.Terminal + SessionDetail(res.Session), Edit: edit,
	})
	if err == nil {
		// Feedback left from an earlier run of a job reset to ready is stale: this worker starts
		// over, and a later redispatch mustn't hand it on.
		err = ticket.ClearFeedback(data, plan.ID)
	}
	return res, err
}

// jobBlockersDone fails unless every job blocking f is done, a superseded one counting as its
// replacements (job.Resolved).
func jobBlockersDone(data string, f *job.Job) error {
	if len(f.BlockedBy) == 0 {
		return nil
	}
	store, err := job.Load(data)
	if err != nil {
		return err
	}
	var open []string
	for _, b := range f.BlockedBy {
		bf := store.Get(b)
		switch {
		case bf == nil:
			return fmt.Errorf("blocker %s: no job %s", job.FormatSerial(b), job.FormatSerial(b))
		case job.Resolved(b, store.Get):
		case bf.Status == ticket.Superseded:
			open = append(open, fmt.Sprintf("%s is superseded by unfinished %v", bf.ID(), job.Replacements(b, store.Get)))
		default:
			open = append(open, fmt.Sprintf("%s is %s", bf.ID(), bf.Status))
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("job %s is blocked: %v", f.ID(), open)
	}
	return nil
}

// PromptRepo is the repo an agent's prompt names for a job worked with cfg (its repo's config):
// its name in a project of several repos, else "".
func PromptRepo(cfg config.Config) string {
	if cfg.MultiRepo() {
		return cfg.Repo
	}
	return ""
}

// promptDependency describes job serial for a worker whose job merges after it. A job that can't
// be read is named by its serial alone.
func (d *Dispatcher) promptDependency(serial int) PromptDependency {
	dep := PromptDependency{ID: job.FormatSerial(serial), Title: "(not found)"}
	f, err := job.Find(d.data(), serial)
	if err != nil {
		return dep
	}
	dep.Title, dep.Status, dep.PR = f.Title(), string(f.Status), f.PR
	dep.Branch = f.Branch
	if rc, err := d.Config.ForRepo(f.Repo); err == nil {
		dep.Repo = PromptRepo(rc)
		if dep.Branch == "" {
			dep.Branch = JobPlanFor(rc, f).Branch
		}
	}
	return dep
}

func (d *Dispatcher) jobPromptData(f *job.Job, plan Plan, redispatch bool) JobPromptData {
	data := JobPromptData{
		Kind: f.Playbook().Kind, ID: f.ID(), Title: f.Title(), SpecPath: f.Path, Branch: plan.Branch, Worktree: plan.Worktree,
		Root: d.root(), Result: job.ResultPath(d.data(), f.Serial), Prototypes: job.PrototypesPath(f), Verify: d.Config.Verify,
		Project: d.Config.Project, Repo: PromptRepo(d.Config), Redispatch: redispatch,
	}
	for _, t := range f.Ordered() {
		data.Tickets = append(data.Tickets, PromptTicket{ID: t.ID.String(), Title: t.Title, Path: t.Path})
	}
	for _, n := range f.MergesAfter {
		data.MergesAfter = append(data.MergesAfter, d.promptDependency(n))
	}
	for _, t := range f.Tickets {
		if t.Status == ticket.Done {
			data.Done = append(data.Done, PromptTicket{ID: t.ID.String(), Title: t.Title, Path: t.Path})
		}
	}
	return data
}
