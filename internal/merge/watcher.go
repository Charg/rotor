// Package merge takes a satisfied job from merging to done according to merge_policy, with one
// PR for the whole job: titled after the job, its body lists each ticket with its commits
// (JobBody). Jobs are given as their ticket.JobID.
//
// With merge_policy pr or auto, Watcher (the reconciler's merge hook) pushes the job's branch,
// opens a PR for it (or adopts the one already open for that head branch), enables auto-merge for
// auto when doctor's safety check passes, and then polls the PR: merged → done, closed → failed,
// and while it is open: a PR behind its base is updated once per head, required checks that fail
// even after one rerun send the job back to its worker (in-progress), counted against
// max_attempts, and a conflict with the base or a review requesting changes sends it back as a PR
// round, counted against max_pr_rounds.
// With merge_policy local, or pr/auto in a repository with no remote, the job waits in merging
// until a person accepts it, and MergeLocal lands its branch on the default branch in the main
// checkout (one squashed commit with local_squash). The reconciler reaps done jobs afterwards.
package merge

import (
	"context"
	"fmt"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// GH runs the gh CLI (doctor.GHCLI does). Tests answer it with canned output.
type GH = doctor.GH

// Target is where reviewed branches go: the merge policy in effect, the remote and the default
// branch.
type Target struct {
	// Policy is the merge policy in effect: Configured, or local when pr or auto has no remote.
	Policy     string
	Configured string
	// Remote is the remote PRs are opened on; "" when Policy is local and there is none.
	Remote string
	// Base is the default branch: what PRs target and local merges go into.
	Base string
}

// Fallback reports whether pr or auto fell back to local for want of a remote.
func (t Target) Fallback() bool { return t.Policy != t.Configured }

// FallbackWarning says that merge_policy fell back to local, or "" if it didn't.
func (t Target) FallbackWarning() string {
	if !t.Fallback() {
		return ""
	}
	return fmt.Sprintf("merge_policy %s, but the repository has no remote: falling back to local", t.Configured)
}

// Resolve works out cfg's Target in the main checkout cfg.Root.
func Resolve(ctx context.Context, git gitx.Git, cfg config.Config) (Target, error) {
	t := Target{Policy: cfg.MergePolicy, Configured: cfg.MergePolicy}
	remote, err := git.Remote(ctx, cfg.Root)
	if err != nil {
		return t, err
	}
	t.Remote = remote
	if remote == "" && t.Policy != config.MergeLocal {
		t.Policy = config.MergeLocal
	}
	t.Base, err = git.DefaultBranch(ctx, cfg.Root, remote)
	if err != nil {
		return t, fmt.Errorf("find the default branch: %w", err)
	}
	return t, nil
}

// subject is the job going through merging, given as its ticket.JobID.
type subject struct {
	ID    ticket.ID
	Title string
	// CommitTitle is the conventional-commit title of the job's PR and merge commit
	// (job.CommitTitle).
	CommitTitle string
	Branch      string // recorded, else the one dispatch would cut
	PR          string
	Worker      string
	Attempts    int
	Job         *job.Job
	// waiting are the jobs of its merges_after not done yet (WaitingOn): while there are any it
	// doesn't merge, so its failing checks are neither rerun nor sent back, auto-merge stays off,
	// a local accept is refused and it doesn't stall.
	waiting []int
	// snap is the PR snapshot this pass is filling in (poll), or nil.
	snap *PRSnapshot
	// cfg is the config of the job's repo (config.Config.ForRepo): its main checkout, remote and
	// host, merge_policy and limits. Everything merging does acts on that repo.
	cfg config.Config
}

// releasedNote names the active jobs of t's repo whose declared touches overlap t's (job.Overlap,
// its shared_touches left out): only a diff_holds release lets one start while t merges. It is ""
// when there are none, or when the jobs can't be read.
func (w *Watcher) releasedNote(t subject) string {
	if t.Job == nil {
		return ""
	}
	store, err := job.Load(w.data())
	if err != nil {
		return ""
	}
	var out []grade.ReleasedJob
	for _, o := range store.Jobs {
		if o.Serial == t.ID.Job || !o.Playbook().Dispatched || !dispatch.Active(o.Status) {
			continue
		}
		if rc, err := t.cfg.ForRepo(o.Repo); err != nil || rc.Repo != t.cfg.Repo {
			continue
		}
		if len(job.Overlap(t.Job.Touches(), o.Touches(), t.cfg.SharedTouches)) > 0 {
			out = append(out, grade.ReleasedJob{ID: o.ID(), Title: o.Title(), Touches: o.Touches()})
		}
	}
	return grade.ReleasedNote(out)
}

// mergeCmd is the command that accepts the subject locally.
func (s subject) mergeCmd() string { return "rotor job merge " + s.ID.String() }

// find loads a job and checks it is in merging. A kind that delivers a report (a spike) never
// reaches merging, and is refused here so no PR is opened or merged for it. The subject carries
// its repo's config, so cfg may be any repo's of the project.
func find(cfg config.Config, id ticket.ID) (subject, error) {
	if !id.IsJob() {
		return subject{}, fmt.Errorf("%s is a ticket: jobs go through merging, not tickets", id)
	}
	f, err := job.Find(cfg.Data, id.Job)
	if err != nil {
		return subject{}, err
	}
	if p := f.Playbook(); p.Deliverable != job.DeliverPR {
		return subject{}, fmt.Errorf("job %s is a %s: it delivers a report, not a PR, and never goes through merging", f.ID(), p.Kind)
	}
	rc, err := cfg.ForRepo(f.Repo)
	if err != nil {
		return subject{}, fmt.Errorf("job %s: %w", f.ID(), err)
	}
	s := subject{ID: id, Title: f.Title(), CommitTitle: job.CommitTitle(f), Branch: or(f.Branch, dispatch.JobPlanFor(rc, f).Branch),
		PR: f.PR, Worker: f.Worker, Attempts: f.Attempts, Job: f, cfg: rc}
	if f.Status != ticket.Merging {
		return s, fmt.Errorf("job %s is %s, not %s", f.ID(), f.Status, ticket.Merging)
	}
	if s.waiting, err = WaitingOn(cfg.Data, f); err != nil {
		return s, err
	}
	return s, nil
}

// change is an edit to make with a move: a new PR (when PR is set) and attempt count (when
// Attempts is above 0).
type change struct {
	PR       *string
	Attempts int
}

// move moves the subject out of merging to status to (to == merging updates it in place), with the
// change applied, logging detail. It returns the logged event.
func (s subject) move(data string, to ticket.Status, detail string, c change) (events.Event, error) {
	edit := func(f *job.Job) error {
		if c.PR != nil {
			f.SetPR(*c.PR)
		}
		if c.Attempts > 0 {
			f.SetAttempts(c.Attempts)
		}
		return nil
	}
	if to == ticket.Merging {
		_, ev, err := job.Update(data, s.ID.Job, ticket.Merging, ticket.Rotor, detail, edit)
		return ev, err
	}
	_, ev, err := job.Transition(data, job.Request{
		Serial: s.ID.Job, From: ticket.Merging, To: to, Actor: ticket.Rotor, Detail: detail, Edit: edit,
	})
	return ev, err
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// data is the project's data directory: its jobs and rotor's state.
func (w *Watcher) data() string { return w.Config.Data }
