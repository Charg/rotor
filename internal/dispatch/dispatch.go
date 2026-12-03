// Package dispatch starts a worker on a ticket and reaps it again.
//
// Under merge_policy auto, a fresh Dispatch first refuses when the default branch has no required
// status checks (doctor.AutoMergeSafe). Dispatch cuts a branch and worktree, writes the worker's
// Claude Code settings, opens a tab in the project's app space (when there is an app), starts the
// worker in a core terminal, answers Claude Code's folder-trust prompt, sends the first prompt and
// moves the ticket to in-progress. Any failure undoes the steps before it and leaves the ticket
// ready. Reap removes the terminal, tab, worktree and local branch.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Worker environment.
const (
	EnvTicket = "ROTOR_TICKET"
	EnvRoot   = "ROTOR_ROOT"
	EnvResult = "ROTOR_RESULT"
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

// Dispatcher dispatches and reaps a project's tickets.
type Dispatcher struct {
	// Config is the project's config; Config.Root is the main checkout.
	Config config.Config
	Core   hc.API
	// App is the desktop app, or nil to run headless. app.ErrUnavailable from it also means headless.
	App app.App
	Git gitx.Git
	// GH runs gh for the merge_policy auto safety check a fresh dispatch makes. It may be nil
	// unless the policy is auto.
	GH doctor.GH
	// Base is what a new branch starts from (default HEAD of the main checkout).
	Base string

	// Poll is how often the worker's state is checked while it boots (default DefaultPoll).
	Poll time.Duration
	// BootTimeout bounds the wait for the worker to come up idle (default DefaultBootTimeout).
	BootTimeout time.Duration
	// ShowTimeout bounds the wait for the app to show the worker in its tab (default
	// app.DefaultShowTimeout).
	ShowTimeout time.Duration
}

// Plan is where a ticket's worker lives. It is derived from the ticket and config alone.
type Plan struct {
	ID       ticket.ID
	Name     string // core terminal name: <project>-NNNNN-NN
	Branch   string // rotor/NNNNN-NN-<slug>
	Worktree string // <worktree_root>/NNNNN-NN
	Tab      string // app tab name: t-NN
}

// PlanFor returns where t's worker lives under cfg.
func PlanFor(cfg config.Config, t *ticket.Ticket) Plan {
	key := fmt.Sprintf("%05d-%02d", t.ID.Feature, t.ID.Number)
	return Plan{
		ID:       t.ID,
		Name:     cfg.Project + "-" + key,
		Branch:   "rotor/" + key + "-" + t.Slug,
		Worktree: filepath.Join(cfg.WorktreeDir(), key),
		Tab:      fmt.Sprintf("t-%02d", t.ID.Number),
	}
}

// Result describes a dispatched worker.
type Result struct {
	Plan
	// Terminal is the worker's core address.
	Terminal string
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

// Dispatch starts a worker on a ready ticket whose blockers are all done.
func (d *Dispatcher) Dispatch(ctx context.Context, id ticket.ID) (Result, error) {
	return d.start(ctx, id, "")
}

// WaitingAnswerNote introduces, in a redispatched worker's first prompt, an answer its dead
// predecessor never received.
const WaitingAnswerNote = "The worker before you asked a question and died before the answer reached it. The answer (also under ## Answer in the ticket):"

// LostFeedbackNote introduces, in a redispatched worker's first prompt, the grader's revision
// feedback its dead predecessor never received (saved by grading under ticket.FeedbackPath).
const LostFeedbackNote = "The worker before you was sent back for revision and died before the grader's feedback reached it. The feedback:"

// RedispatchDetail starts the event-log detail of every redispatch, so the reconciler can count
// them.
const RedispatchDetail = "redispatch"

// Redispatch starts a new worker on an in-progress ticket whose worker died (its terminal finished
// or is gone), on the same branch. It removes the dead worker's terminals and tabs, keeps the
// worktree (re-adding it on the branch if it was removed), and records the new worker on the
// ticket with an event whose detail starts with RedispatchDetail and gives reason. The ticket
// stays in-progress; a failure undoes the new worker and leaves the ticket as it was.
func (d *Dispatcher) Redispatch(ctx context.Context, id ticket.ID, reason string) (Result, error) {
	return d.start(ctx, id, or(reason, "worker died"))
}

// start is Dispatch, or Redispatch when redispatch (its reason) is set.
func (d *Dispatcher) start(ctx context.Context, id ticket.ID, redispatch string) (res Result, err error) {
	root := d.root()
	t, err := ticket.Find(root, id)
	if err != nil {
		return Result{}, err
	}
	want := ticket.Ready
	if redispatch != "" {
		want = ticket.InProgress
	}
	if t.Status != want {
		return Result{}, fmt.Errorf("ticket %s is %s, not %s", id, t.Status, want)
	}
	plan := PlanFor(d.Config, t)
	if redispatch == "" {
		if err := blockersDone(root, t); err != nil {
			return Result{}, err
		}
		if err := d.autoMergeSafe(ctx); err != nil {
			return Result{}, err
		}
	} else {
		plan.Branch, plan.Worktree = or(t.Branch, plan.Branch), or(t.Worktree, plan.Worktree)
		// Before clearWorkers removes the terminals that tell whether an earlier start got its
		// carried-over texts out.
		if err := d.settleCarryover(ctx, t); err != nil {
			return Result{}, fmt.Errorf("settle carried-over texts: %w", err)
		}
		if err := d.clearWorkers(ctx, t); err != nil {
			return Result{}, fmt.Errorf("remove the dead worker: %w", err)
		}
	}
	res.Plan = plan

	var u undo
	step := "check"
	defer func() {
		if err == nil {
			return
		}
		// Undo with a context of its own: ctx may be what was cancelled.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		err = &StepError{Step: step, Err: err, Undo: u.run(cleanup)}
	}()

	step = "worktree"
	_, err = os.Stat(plan.Worktree)
	switch {
	case err == nil && redispatch != "":
		// The dead worker's worktree, with whatever it left uncommitted: carry on in it.
	case !errors.Is(err, fs.ErrNotExist):
		return res, fmt.Errorf("%s already exists (reap the ticket first)", plan.Worktree)
	default:
		if err := os.MkdirAll(filepath.Dir(plan.Worktree), 0o755); err != nil {
			return res, err
		}
		created, err := d.Git.AddWorktree(ctx, root, plan.Worktree, plan.Branch, or(d.Base, "HEAD"))
		if err != nil {
			return res, err
		}
		if created {
			u.push(func(ctx context.Context) error { return d.Git.DeleteBranch(ctx, root, plan.Branch) })
		}
		u.push(func(ctx context.Context) error { return d.Git.RemoveWorktree(ctx, root, plan.Worktree) })
	}

	step = "settings"
	settings, err := writeSettings(plan.Worktree, WorkerSettings(id, plan.Branch, plan.Worktree, d.Config.Verify))
	if err != nil {
		return res, err
	}

	step = "prompt"
	prompt, err := RenderPrompt(root, d.Config.Worker.Prompt, d.promptData(t, plan))
	if err != nil {
		return res, err
	}
	// Revision feedback and an answer the dead worker never got go to the new one.
	var feedback, waiting string
	if redispatch != "" {
		if feedback, err = ticket.PendingFeedback(root, id); err != nil {
			return res, err
		}
		if feedback != "" {
			prompt += "\n\n" + LostFeedbackNote + "\n\n" + feedback
		}
		if waiting, err = ticket.PendingAnswer(root, id); err != nil {
			return res, err
		}
		if waiting != "" {
			prompt += "\n\n" + WaitingAnswerNote + "\n\n" + waiting
		}
	}

	step = "space"
	space, err := d.space(ctx, &res)
	if err != nil {
		return res, err
	}

	step = "run"
	term, tab, err := app.OpenTerminalTab(ctx, d.App, d.Core, space, plan.Tab, hc.RunParams{
		Argv: append(slices.Clone(d.Config.Worker.Command), "--settings", settings),
		Cwd:  plan.Worktree,
		Env:  d.workerEnv(id),
		Labels: map[string]string{
			hc.LabelProject: d.Config.Project, hc.LabelRole: hc.RoleWorker, hc.LabelTicket: id.String(),
		},
		Name: plan.Name,
	}, app.ShowTimeout(d.ShowTimeout), app.ShowPoll(d.Poll))
	if err != nil {
		return res, err
	}
	res.Terminal = term.Address
	if tab.ID != "" {
		res.Space, res.TabID = space, tab.ID
	} else if res.Headless == "" {
		res.Headless = "app unavailable"
	}
	u.push(func(ctx context.Context) error {
		return app.CloseTerminalTab(ctx, d.App, d.Core, term.Address, res.TabID)
	})

	step = "record"
	if err := saveRecord(root, id, Record{Terminal: term.Address, Space: res.Space, Tab: res.TabID}); err != nil {
		return res, err
	}
	u.push(func(context.Context) error { return removeRecord(root, id) })

	step = "boot"
	if err := d.boot(ctx, term.Address); err != nil {
		return res, err
	}

	step = "send"
	// Record where the texts are going before they go, so a restart after the send doesn't send
	// them twice (settleCarryover). A failed start closes the worker, so the texts wait again.
	for _, carried := range []struct{ path, text string }{
		{ticket.FeedbackPath(root, id), feedback}, {ticket.AnswerPath(root, id), waiting},
	} {
		if carried.text == "" {
			continue
		}
		if err := ticket.MarkSending(carried.path, term.Address); err != nil {
			return res, err
		}
		u.push(func(context.Context) error { return ticket.UnmarkSending(carried.path) })
	}
	sent, err := hc.SendWhenReady(ctx, d.Core, hc.SendParams{Terminal: term.Address, Text: prompt})
	if err != nil {
		return res, err
	}
	if sent.Outcome != hc.SendDelivered {
		return res, fmt.Errorf("worker %s is %s", term.Address, sent)
	}

	step = "transition"
	edit := func(t *ticket.Ticket) error {
		t.SetWorker(term.Address)
		t.SetBranch(plan.Branch)
		t.SetWorktree(plan.Worktree)
		return nil
	}
	if redispatch != "" {
		_, _, err = ticket.Update(root, id, ticket.InProgress, ticket.Rotor,
			RedispatchDetail+": "+redispatch+"; worker "+term.Address, edit)
		if err == nil && feedback != "" {
			err = ticket.ClearFeedback(root, id)
		}
		if err == nil && waiting != "" {
			err = ticket.ClearAnswer(root, id)
		}
		return res, err
	}
	_, _, err = ticket.Transition(root, ticket.Request{
		ID: id, From: ticket.Ready, To: ticket.InProgress, Actor: ticket.Rotor, Detail: "worker " + term.Address,
		Edit: edit,
	})
	if err == nil {
		// Feedback left from an earlier run of a ticket reset to ready is stale: this worker starts
		// over, and a later redispatch mustn't hand it on.
		err = ticket.ClearFeedback(root, id)
	}
	return res, err
}

// blockersDone fails unless every ticket blocking t is done.
func blockersDone(root string, t *ticket.Ticket) error {
	var open []string
	for _, b := range t.BlockedBy {
		bt, err := ticket.Find(root, b)
		if err != nil {
			return fmt.Errorf("blocker %s: %w", b, err)
		}
		if bt.Status != ticket.Done {
			open = append(open, fmt.Sprintf("%s is %s", b, bt.Status))
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("ticket %s is blocked: %v", t.ID, open)
	}
	return nil
}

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

func (d *Dispatcher) promptData(t *ticket.Ticket, plan Plan) PromptData {
	data := PromptData{
		ID: t.ID.String(), Title: t.Title, TicketPath: t.Path, Branch: plan.Branch, Worktree: plan.Worktree,
		Root: d.root(), Result: ticket.ResultPath(d.root(), t.ID), Verify: d.Config.Verify, Project: d.Config.Project,
	}
	spec := filepath.Join(filepath.Dir(filepath.Dir(t.Path)), "spec.md")
	if _, err := os.Stat(spec); err == nil {
		data.SpecPath = spec
	}
	return data
}

func (d *Dispatcher) workerEnv(id ticket.ID) map[string]string {
	return AgentEnv(map[string]string{
		EnvTicket: id.String(),
		EnvRoot:   d.root(),
		EnvResult: ticket.ResultPath(d.root(), id),
	})
}

// space returns the project's space in the app, or "" (with res.Headless set) to run headless:
// no app, no space recorded, or the recorded space is no longer open.
func (d *Dispatcher) space(ctx context.Context, res *Result) (string, error) {
	if d.App == nil {
		res.Headless = "no app"
		return "", nil
	}
	st, err := app.LoadState(d.root())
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
	for {
		t, err := d.Core.Get(ctx, addr)
		if err != nil {
			return err
		}
		st := t.LiveState()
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
