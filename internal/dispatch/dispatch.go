// Package dispatch starts a worker on a ticket and reaps it again.
//
// Dispatch cuts a branch and worktree, writes the worker's Claude Code settings, opens a tab in the
// project's app space (when there is an app), starts the worker in a core terminal, answers Claude
// Code's folder-trust prompt, sends the first prompt and moves the ticket to in-progress. Any
// failure undoes the steps before it and leaves the ticket ready. Reap removes the terminal, tab,
// worktree and local branch.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Labels rotor puts on its terminals.
const (
	LabelProject = "rotor.project"
	LabelRole    = "rotor.role"
	LabelTicket  = "rotor.ticket"
	RoleWorker   = "worker"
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
	DefaultShowTimeout = 10 * time.Second
)

// Dispatcher dispatches and reaps a project's tickets.
type Dispatcher struct {
	// Config is the project's config; Config.Root is the main checkout.
	Config config.Config
	Core   hc.API
	// App is the desktop app, or nil to run headless. app.ErrUnavailable from it also means headless.
	App app.App
	Git gitx.Git
	// Base is what a new branch starts from (default HEAD of the main checkout).
	Base string

	// Poll is how often the worker's state is checked while it boots (default DefaultPoll).
	Poll time.Duration
	// BootTimeout bounds the wait for the worker to come up idle (default DefaultBootTimeout).
	BootTimeout time.Duration
	// ShowTimeout bounds the wait for the app to show the worker in its tab (default
	// DefaultShowTimeout).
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
	} else {
		plan.Branch, plan.Worktree = or(t.Branch, plan.Branch), or(t.Worktree, plan.Worktree)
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

	step = "tab"
	placeholder, err := d.openTab(ctx, &res, &u)
	if err != nil {
		return res, err
	}

	step = "run"
	labels := map[string]string{
		LabelProject: d.Config.Project, LabelRole: RoleWorker, LabelTicket: id.String(),
	}
	if res.TabID != "" {
		labels[app.LabelSpace], labels[app.LabelTab] = res.Space, res.TabID
	}
	term, err := d.Core.Run(ctx, hc.RunParams{
		Argv:   append(slices.Clone(d.Config.Worker.Command), "--settings", settings),
		Cwd:    plan.Worktree,
		Env:    d.workerEnv(id),
		Labels: labels,
		Name:   plan.Name,
	})
	if err != nil {
		return res, err
	}
	res.Terminal = term.Address
	u.push(func(ctx context.Context) error { return removeTerminal(ctx, d.Core, term.Address) })

	if placeholder != "" {
		step = "show"
		if err := d.waitShown(ctx, res); err != nil {
			return res, err
		}
		if err := removeTerminal(ctx, d.Core, placeholder); err != nil {
			return res, fmt.Errorf("remove the tab's own terminal %s: %w", placeholder, err)
		}
	}

	step = "boot"
	if err := d.boot(ctx, term.Address); err != nil {
		return res, err
	}

	step = "send"
	if _, err := d.Core.Send(ctx, hc.SendParams{Terminal: term.Address, Text: prompt, If: hc.StatusIdle}); err != nil {
		return res, err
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
		return res, err
	}
	_, _, err = ticket.Transition(root, ticket.Request{
		ID: id, From: ticket.Ready, To: ticket.InProgress, Actor: ticket.Rotor, Detail: "worker " + term.Address,
		Edit: edit,
	})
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
	env := map[string]string{}
	for _, k := range SessionEnv {
		env[k] = ""
	}
	maps.Copy(env, map[string]string{
		EnvTicket: id.String(),
		EnvRoot:   d.root(),
		EnvResult: ticket.ResultPath(d.root(), id),
	})
	return env
}

// openTab opens the worker's tab in the project's space and returns the terminal the app started in
// it, which dispatch replaces with the worker. Without an app, a recorded space, or that space in
// the window, it sets res.Headless and returns "".
func (d *Dispatcher) openTab(ctx context.Context, res *Result, u *undo) (string, error) {
	if d.App == nil {
		res.Headless = "no app"
		return "", nil
	}
	space, err := spaceID(d.root())
	if err != nil {
		return "", err
	}
	if space == "" {
		res.Headless = "no space recorded in " + appStateFile + " (run rotor init)"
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
	created, err := d.App.NewTab(ctx, app.NewTab{Space: space, Name: res.Tab, Folder: res.Worktree, Focus: new(false)})
	if errors.Is(err, app.ErrUnavailable) {
		res.Headless = err.Error()
		return "", nil
	}
	if err != nil {
		return "", err
	}
	res.Space, res.TabID = space, created.Tab
	u.push(func(ctx context.Context) error { return closeTab(ctx, d.App, created.Tab) })
	if created.Terminal != "" {
		u.push(func(ctx context.Context) error { return removeTerminal(ctx, d.Core, created.Terminal) })
	}
	return created.Terminal, nil
}

// waitShown waits until the app shows the worker in its tab, so that removing the tab's own
// terminal doesn't close the tab under it.
func (d *Dispatcher) waitShown(ctx context.Context, res Result) error {
	ctx, cancel := context.WithTimeout(ctx, or(d.ShowTimeout, DefaultShowTimeout))
	defer cancel()
	for {
		layout, err := d.App.List(ctx)
		if err != nil {
			return err
		}
		if _, tab, ok := layout.FindTerminal(res.Terminal); ok && tab.ID == res.TabID {
			return nil
		}
		if err := sleep(ctx, or(d.Poll, DefaultPoll)); err != nil {
			return fmt.Errorf("app never showed %s in tab %s: %w", res.Terminal, res.TabID, err)
		}
	}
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
