package dispatch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/job"
)

// Owner is what a detached worktree (AddDetached) is for: a job (its review and landing
// worktrees) or a goal (its measure worktree). Exactly one of Job and Goal is set.
type Owner struct {
	Job  *job.Job
	Goal string
}

// JobOwner is the Owner of job f's review and landing worktrees.
func JobOwner(f *job.Job) Owner { return Owner{Job: f} }

// GoalOwner is the Owner of goal slug's measure worktree.
func GoalOwner(slug string) Owner { return Owner{Goal: slug} }

func (o Owner) String() string {
	if o.Job != nil {
		return "job " + o.Job.ID()
	}
	return "goal " + o.Goal
}

// check refuses an Owner that names neither a job nor a goal, or both.
func (o Owner) check() error {
	if (o.Job == nil) == (o.Goal == "") {
		return errors.New("a detached worktree is a job's or a goal's: name exactly one")
	}
	return nil
}

// slotOwner is what the worktree's slot record names: the job's serial, or the goal.
func (o Owner) slotOwner() (jobID, goalSlug string) {
	if o.Job != nil {
		return o.Job.ID(), ""
	}
	return "", o.Goal
}

// plan is the Plan the setup and teardown commands of o's detached worktree at path see in repo
// rc: ROTOR_WORKTREE is path; for a job ROTOR_JOB is the job and ROTOR_BRANCH its branch, for a
// goal both are empty.
func (o Owner) plan(rc config.Config, path string) Plan {
	if o.Job == nil {
		return Plan{Name: rc.Project + "-goal-" + o.Goal, Worktree: path}
	}
	plan := JobPlanFor(rc, o.Job)
	plan.Worktree, plan.Branch = path, or(o.Job.Branch, plan.Branch)
	return plan
}

// in is a copy of d working in repo rc.
func (d *Dispatcher) in(rc config.Config) *Dispatcher {
	c := *d
	c.Config = rc
	return &c
}

// AddDetached makes path a worktree of repo rc (a config.Config.ForRepo of d's project) detached at
// sha for owner, and runs the repo's setup commands in it (HookEnv). A worktree already at path is
// kept when it is checked out at sha, else replaced. A new one claims a slot first when the
// project has [slots] (its record naming owner); with none free it fails with slot.ErrNone and
// makes nothing. A failed setup removes the new worktree, teardown first, on app.Rollback's
// context, and reports the setup's error. Every detached worktree rotor makes (review, landing,
// measure) is made by it.
func (d *Dispatcher) AddDetached(ctx context.Context, rc config.Config, path, sha string, owner Owner) error {
	if err := owner.check(); err != nil {
		return err
	}
	d = d.in(rc)
	root := d.root()
	paths, err := d.Git.Worktrees(ctx, root)
	if err != nil {
		return err
	}
	if HasWorktree(paths, path) {
		head, err := d.Git.Run(ctx, path, "rev-parse", "HEAD")
		if err == nil && head == sha {
			return nil
		}
		if _, err := d.RemoveDetached(ctx, rc, path, owner); err != nil {
			return err
		}
	} else if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s exists and is not a worktree: remove it", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	jobID, goalSlug := owner.slotOwner()
	n, err := d.claimSlot(ctx, path, jobID, goalSlug)
	if err != nil {
		return fmt.Errorf("detached worktree %s: %w", path, err)
	}
	if _, err := d.Git.Run(ctx, root, "worktree", "add", "--quiet", "--detach", path, sha); err != nil {
		return errors.Join(fmt.Errorf("add detached worktree %s: %w", path, err), d.releaseSlot(path))
	}
	if len(d.Config.Setup) == 0 {
		return nil
	}
	plan := owner.plan(rc, path)
	plan.Slot = n
	if err := hook.Run(ctx, path, HookEnv(root, plan), d.Config.Setup, d.HookTimeout); err != nil {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		_, rerr := d.RemoveDetached(cleanup, rc, path, owner)
		return errors.Join(err, rerr)
	}
	return nil
}

// RemoveDetached removes owner's detached worktree at path of repo rc, running the repo's teardown
// commands in it first, then frees its slot. A failed teardown never keeps the worktree: it comes
// back as note (teardownNote), and err is only a failure to remove it. A path git doesn't list is
// skipped, its slot freed.
func (d *Dispatcher) RemoveDetached(ctx context.Context, rc config.Config, path string, owner Owner) (note string, err error) {
	if err := owner.check(); err != nil {
		return "", err
	}
	d = d.in(rc)
	root := d.root()
	paths, err := d.Git.Worktrees(ctx, root)
	if err != nil {
		return "", err
	}
	if !HasWorktree(paths, path) {
		return "", d.releaseSlot(path)
	}
	if len(d.Config.Teardown) > 0 {
		note = teardownNote(d.teardown(ctx, owner.plan(rc, path)))
	}
	if err := d.Git.RemoveWorktree(ctx, root, path); err != nil {
		return note, err
	}
	return note, d.releaseSlot(path)
}

// measureSuffix ends a measure worktree's base name.
const measureSuffix = "-measure"

// MeasureWorktree is where goal slug's measure runs in its measure repo rc:
// <worktree_root>/<project>-goal-<slug>-measure.
func MeasureWorktree(rc config.Config, slug string) string {
	return filepath.Join(rc.WorktreeDir(), rc.Project+"-goal-"+slug+measureSuffix)
}

// NamedGoal reads the goal slug from base, a worktree's base name, when it is named the way rotor
// names a goal's measure worktree under cfg (<project>-goal-<slug>-measure). Like NamedSerial it
// doesn't say the worktree is under cfg.WorktreeDir: the caller checks.
func NamedGoal(cfg config.Config, base string) (slug string, ok bool) {
	rest, found := strings.CutPrefix(base, cfg.Project+"-goal-")
	if !found {
		return "", false
	}
	slug, found = strings.CutSuffix(rest, measureSuffix)
	if !found || goal.CheckSlug(slug) != nil {
		return "", false
	}
	return slug, true
}

// defaultRef is the ref of the default branch def that jobs are cut from and the measure runs
// at: remote's, or the local branch under merge_policy local without local_push, where merges
// land only there.
func defaultRef(rc config.Config, remote, def string) string {
	if rc.MergePolicy == config.MergeLocal && !rc.LocalPush {
		return "refs/heads/" + def
	}
	return "refs/remotes/" + remote + "/" + def
}

// DefaultHead is the commit at the head of repo rc's default branch: its remote's, fetched first
// (the last fetched one when the fetch fails), or the local default branch under merge_policy
// local without local_push; with no remote, the main checkout's HEAD.
func (d *Dispatcher) DefaultHead(ctx context.Context, rc config.Config) (string, error) {
	d = d.in(rc)
	root := d.root()
	remote, err := d.Git.Remote(ctx, root)
	if err != nil {
		return "", err
	}
	if remote == "" {
		return d.Git.Run(ctx, root, "rev-parse", "HEAD")
	}
	def, err := d.Git.DefaultBranch(ctx, root, remote)
	if err != nil {
		return "", fmt.Errorf("find %s's default branch: %w", remote, err)
	}
	fctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	ferr := d.Git.Fetch(fctx, root, remote, def)
	cancel()
	ref := defaultRef(rc, remote, def)
	sha, err := d.Git.Run(ctx, root, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", errors.Join(err, ferr)
	}
	return sha, nil
}
