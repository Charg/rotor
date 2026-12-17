// Package dispatch starts a worker on a job and reaps it again.
//
// Under merge_policy auto, a fresh DispatchJob first refuses when the default branch has no
// required status checks (doctor.AutoMergeSafe). DispatchJob cuts a branch and worktree, writes
// the worker's Claude Code settings, opens a tab in the project's app space (when there is an app),
// runs the project's setup commands in a fresh worktree, starts the worker in a core terminal, answers Claude Code's folder-trust prompt, sends the first
// prompt and moves the job to in-progress. Any failure undoes the steps before it and leaves
// the job ready. Reap removes the terminals, tabs, worktree and local branch.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/ticket"
)

// Worker environment, besides EnvJob.
const (
	EnvRoot   = "ROTOR_ROOT"
	EnvResult = "ROTOR_RESULT"
)

// Setup and teardown environment (HookEnv), besides EnvRoot and EnvJob.
const (
	EnvWorktree = "ROTOR_WORKTREE"
	EnvBranch   = "ROTOR_BRANCH"
)

// SessionEnv are variables a Claude Code session sets for the programs it runs. A core started from
// inside one passes them on to every terminal, where they would make the worker think it is nested
// in that session, so dispatch blanks them. Configuration variables (CLAUDE_CODE_DISABLE_*, ...) are
// left alone.
var SessionEnv = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION",
	"CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_CHILD_NOTES_DIR",
	"CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_CODE_EXECPATH",
	"CLAUDE_CODE_SSE_PORT",
	"CLAUDE_PID",
}

// Default timings.
const (
	DefaultPoll        = 500 * time.Millisecond
	DefaultBootTimeout = 3 * time.Minute
)

// Dispatcher dispatches and reaps a project's jobs.
type Dispatcher struct {
	// Config is the project's config; Config.Root is the main checkout. Every step that works one
	// job works in the job's repo (ForJob), whatever repo Config is.
	Config config.Config
	Core   hc.API
	// App is the desktop app, or nil to run headless. app.ErrUnavailable from it also means headless.
	App app.App
	Git gitx.Git
	// GH runs gh for the merge_policy auto safety check a fresh dispatch makes. It may be nil
	// unless the policy is auto.
	GH doctor.GH
	// Base is what a new branch starts from. Empty means the remote's default branch, fetched first,
	// or HEAD of the main checkout when there is no remote or the fetch fails.
	Base string

	// Poll is how often the worker's state is checked while it boots (default DefaultPoll).
	Poll time.Duration
	// BootTimeout bounds the wait for the worker to come up idle (default DefaultBootTimeout).
	BootTimeout time.Duration
	// ShowTimeout bounds the wait for the app to show the worker in its tab (default
	// app.DefaultShowTimeout).
	ShowTimeout time.Duration
	// HookTimeout bounds each setup and teardown command (default hook.Timeout).
	HookTimeout time.Duration
}

// Plan is where a job's worker lives. It is derived from the job and config alone (see
// JobPlanFor).
type Plan struct {
	ID       ticket.ID // the job's ticket.JobID
	Name     string    // core terminal name: <project>-NNNNN
	Branch   string    // rotor/NNNNN-<slug>
	Worktree string    // <worktree_root>/NNNNN
	Tab      string    // app tab name: f-NNNNN
	// Slot is the worktree's slot (internal/slot), 0 when it holds none.
	Slot int
}

// Result describes a dispatched worker.
type Result struct {
	Plan
	// Terminal is the worker's core address.
	Terminal string
	// Session is the worker's session id, "" when its command has no config.SessionPlaceholder.
	Session string
	// Space and TabID place the worker in the app; both "" when headless.
	Space, TabID string
	// Headless says why the worker has no tab, when it hasn't.
	Headless string
}

// StepError is a dispatch step that failed. Dispatch has already undone the earlier steps; Undo
// lists anything it could not undo.
type StepError struct {
	Step string
	Err  error
	Undo error
}

func (e *StepError) Error() string {
	s := e.Step + ": " + e.Err.Error()
	if e.Undo != nil {
		s += " (and undoing earlier steps failed: " + e.Undo.Error() + ")"
	}
	return s
}

func (e *StepError) Unwrap() error { return e.Err }

// BlockedError means the worker stopped on a prompt dispatch must not answer.
type BlockedError struct {
	State hc.LiveState
}

func (e *BlockedError) Error() string {
	return fmt.Sprintf("worker is blocked on a prompt rotor won't answer: %s", e.State)
}

func (d *Dispatcher) root() string { return d.Config.Root }

// ForJob returns a copy of d whose Config is that of job f's repo (config.Config.ForRepo): its
// main checkout, worktree_root, setup, teardown, verify, agents and limits. Everything that works
// one job (dispatch, reap, grading, review) goes through it; it fails when the project has no repo
// of f's name.
func (d *Dispatcher) ForJob(f *job.Job) (*Dispatcher, error) {
	cfg, err := d.Config.ForRepo(f.Repo)
	if err != nil {
		return nil, fmt.Errorf("job %s: %w", f.ID(), err)
	}
	c := *d
	c.Config = cfg
	return &c, nil
}

// data is the project's data directory: its jobs and rotor's state.
func (d *Dispatcher) data() string { return d.Config.Data }

// HookEnv is the environment the project's setup and teardown commands run with in plan's
// worktree, root being the main checkout.
func HookEnv(root string, plan Plan) map[string]string {
	env := map[string]string{
		EnvRoot:     root,
		EnvJob:      plan.ID.String(),
		EnvWorktree: plan.Worktree,
		EnvBranch:   plan.Branch,
	}
	if plan.Slot > 0 {
		env[EnvSlot] = strconv.Itoa(plan.Slot)
	}
	return env
}

// teardown runs the project's teardown commands in plan's worktree, with the slot the worktree
// holds when plan names none. A failure says so and which command failed; callers remove the
// worktree anyway.
func (d *Dispatcher) teardown(ctx context.Context, plan Plan) error {
	if plan.Slot == 0 {
		plan.Slot = slot.Of(d.data(), plan.Worktree)
	}
	if err := hook.Run(ctx, plan.Worktree, HookEnv(d.root(), plan), d.Config.Teardown, d.HookTimeout); err != nil {
		return fmt.Errorf("teardown failed: %w", err)
	}
	return nil
}

func or[T comparable](v, def T) T {
	var zero T
	if v == zero {
		return def
	}
	return v
}

// undo collects the steps that reverse what dispatch did so far, run last-first.
type undo struct {
	steps []func(context.Context) error
}

func (u *undo) push(fn func(context.Context) error) { u.steps = append(u.steps, fn) }

func (u *undo) run(ctx context.Context) error {
	var errs []error
	for _, fn := range slices.Backward(u.steps) {
		errs = append(errs, fn(ctx))
	}
	return errors.Join(errs...)
}

// WaitingJobAnswerNote introduces, in a redispatched job worker's first prompt, an answer
// its dead predecessor never received.
const WaitingJobAnswerNote = "The worker before you asked a question and died before the answer reached it. The answer (also under ## Answer in the ticket it asked on, or in the spec):"

// LostFeedbackNote introduces, in a redispatched worker's first prompt, the grader's revision
// feedback its dead predecessor never received (saved by grading under ticket.FeedbackPath).
const LostFeedbackNote = "The worker before you was sent back for revision and died before the grader's feedback reached it. The feedback:"

// RedispatchDetail starts the event-log detail of every redispatch, so the reconciler can count
// them.
const RedispatchDetail = "redispatch"

// autoMergeSafe refuses a fresh dispatch under merge_policy auto when the default branch has no
// required status checks (doctor.AutoMergeSafe): the worker's PR would merge the moment it opened.
// auto with no remote falls back to local (review.Target.Fallback) and isn't checked.
func (d *Dispatcher) autoMergeSafe(ctx context.Context) error {
	if d.Config.MergePolicy != config.MergeAuto {
		return nil
	}
	root := d.root()
	remote, err := d.Git.Remote(ctx, root)
	if err != nil {
		return err
	}
	if remote == "" {
		return nil
	}
	base, err := d.Git.DefaultBranch(ctx, root, remote)
	if err != nil {
		return fmt.Errorf("find the default branch: %w", err)
	}
	if d.GH == nil {
		return fmt.Errorf("merge_policy auto: no gh to check %s's required status checks", base)
	}
	if _, err := doctor.AutoMergeSafe(ctx, d.GH, root, base); err != nil {
		return fmt.Errorf("merge_policy auto: %w; fix: %s", err, doctor.AutoMergeFix(base))
	}
	return nil
}

// space returns the project's space in the app, or "" (with res.Headless set) to run headless:
// no app, no space recorded, or the recorded space is no longer open.
func (d *Dispatcher) space(ctx context.Context, res *Result) (string, error) {
	if d.App == nil {
		res.Headless = "no app"
		return "", nil
	}
	st, err := app.LoadState(d.data())
	if err != nil {
		return "", err
	}
	space := st.SpaceID
	if space == "" {
		res.Headless = "no space recorded in " + app.StateFile + " (run rotor init)"
		return "", nil
	}
	layout, err := d.App.List(ctx)
	if errors.Is(err, app.ErrUnavailable) {
		res.Headless = err.Error()
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, ok := layout.Space(space); !ok {
		res.Headless = "space " + space + " is not open in the app (run rotor init)"
		return "", nil
	}
	return space, nil
}

// boot waits for the worker to come up idle, answering the folder-trust prompt (and nothing else)
// on the way.
func (d *Dispatcher) boot(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, or(d.BootTimeout, DefaultBootTimeout))
	defer cancel()
	trusted := false
	var last *hc.LiveState // the state the last read saw; nil before the first
	for {
		t, err := d.Core.Get(ctx, addr)
		if err != nil {
			// The deadline can land between a poll and this read: say what the worker was doing.
			if last != nil && ctx.Err() != nil {
				return fmt.Errorf("worker never came up idle (last %s): %w", *last, err)
			}
			return err
		}
		st := t.LiveState()
		last = &st
		switch st.Phase {
		case hc.PhaseIdle:
			return nil
		case hc.PhaseBooting, hc.PhaseWorking:
		case hc.PhaseBlocked:
			if !st.TrustPrompt() {
				return &BlockedError{State: st}
			}
			// The status can stay on the prompt for a moment after the answer: answer it once.
			if !trusted {
				if _, err := d.Core.Keys(ctx, addr, "down", "enter"); err != nil {
					return fmt.Errorf("answer the folder-trust prompt: %w", err)
				}
				trusted = true
			}
		default:
			return fmt.Errorf("worker did not start: %s", st)
		}
		if err := sleep(ctx, or(d.Poll, DefaultPoll)); err != nil {
			return fmt.Errorf("worker never came up idle (last %s): %w", st, err)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
