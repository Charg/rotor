package merge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/ticket"
)

// Pre-push verify states (LandingVerify.State).
const (
	VerifyRunning   = "running"
	VerifySatisfied = "satisfied"
	VerifyFailed    = "failed"
	// VerifyLost: the run ended without a verdict; rotor logged a stall and won't push the target.
	VerifyLost = "lost"
	// VerifyStopped: the run was stopped because the job left merging (a conflict bounce).
	VerifyStopped = "stopped"
)

// Verifier runs a job's verify commands on the commit an auto-accept would push, out of the
// reconciler's pass (a terminal running `rotor grade verify --landing`). TerminalVerifier is the
// real one.
type Verifier interface {
	// Start adds job f's landing worktree (dispatch.LandingWorktree) detached at target and starts
	// verify in it, writing its verdict to verdict. It fails with slot.ErrNone when no slot is free.
	Start(ctx context.Context, f *job.Job, target, verdict string) (VerifyRun, error)
	// Alive reports whether run's terminal still runs.
	Alive(ctx context.Context, run VerifyRun) (bool, error)
	// Stop closes run's terminal and tab and removes its worktree. Call it on app.Rollback's
	// context.
	Stop(ctx context.Context, f *job.Job, run VerifyRun) error
}

// VerifyRun is a started pre-push verify: its terminal, tab and worktree.
type VerifyRun struct {
	Terminal string `json:"terminal,omitempty"`
	Tab      string `json:"tab,omitempty"`
	Worktree string `json:"worktree,omitempty"`
}

// LandingVerify is the pre-push verify of one target (AutoLand.Verify): a target that needed one
// is pushed only once State is VerifySatisfied.
type LandingVerify struct {
	Target string    `json:"target"`
	State  string    `json:"state"`
	Run    VerifyRun `json:"run,omitzero"`
	// Feedback is a failed verdict's, for the worker; Sent: it reached the worker or was saved
	// for the next one.
	Feedback string `json:"feedback,omitempty"`
	Sent     bool   `json:"sent,omitempty"`
}

// LandingVerdictPath is where the pre-push verify of target for job id writes its verdict, next to
// the merge record: <data>/state/merge/<NNNNN>-<NN>.verify-<target>.json.
func LandingVerdictPath(data string, id ticket.ID, target string) string {
	return filepath.Join(data, home.State, "merge", fmt.Sprintf("%05d-%02d.verify-%s.json", id.Job, id.Number, target))
}

// LandingTab is the app tab of job serial's pre-push verify.
func LandingTab(serial int) string { return "v-" + job.FormatSerial(serial) }

// baseMoved reports whether landing l needs a pre-push verify: the base it was built on (the
// remote's, just fetched) has commits the graded branch tip lacks.
func (w *Watcher) baseMoved(ctx context.Context, l Landing) (bool, error) {
	in, err := w.Git.IsAncestor(ctx, w.Config.Root, l.BaseBefore, l.BranchTip)
	return !in, err
}

// verifyGate is prePush's pre-push verify of landing l (when the base moved since grading). It
// returns nil when l's target may be pushed: no verify needed, or a satisfied one. Otherwise it
// starts the run (one per target; another target's running one is stopped first), collects a
// finished one (satisfied: pushed on this pass; needs revision: the job goes back to its worker,
// counted against max_attempts) and holds the push meanwhile with a *heldError.
func (w *Watcher) verifyGate(ctx context.Context, t subject, round int, a AutoLand, l Landing) error {
	moved, err := w.baseMoved(ctx, l)
	if err != nil || !moved {
		return err
	}
	if v := a.Verify; v != nil && v.Target == l.Target {
		switch v.State {
		case VerifySatisfied:
			return nil
		case VerifyRunning:
			return w.collectVerify(ctx, t, round, *v)
		case VerifyFailed:
			return w.verifyBounce(ctx, t, round, *v)
		}
		return &heldError{}
	}
	if v := a.Verify; v != nil && v.State == VerifyRunning {
		if err := w.stopVerify(ctx, t, *v); err != nil {
			return err
		}
	}
	if w.Verifier == nil {
		return fmt.Errorf("the base moved since grading, so %s needs verify before the push, and there is no terminal to run it in", short(l.Target))
	}
	verdict := LandingVerdictPath(w.data(), t.ID, l.Target)
	if err := os.Remove(verdict); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := w.jobOf(t)
	if err != nil {
		return err
	}
	run, err := w.Verifier.Start(ctx, f, l.Target, verdict)
	if errors.Is(err, slot.ErrNone) {
		var logged bool
		err := w.updateAuto(t.ID, round, func(a *AutoLand) {
			logged = a.State == AutoVerifying && a.Detail == slot.ErrNone.Error()
			a.State, a.Detail = AutoVerifying, slot.ErrNone.Error()
		})
		if err != nil || logged {
			return hold(err)
		}
		return &heldError{detail: "auto-accept: no free slot for the pre-push verify of " + short(l.Target) + "; waiting"}
	}
	if err != nil {
		return fmt.Errorf("start the pre-push verify of %s: %w", short(l.Target), err)
	}
	err = w.updateAuto(t.ID, round, func(a *AutoLand) {
		a.State, a.Detail = AutoVerifying, ""
		a.Verify = &LandingVerify{Target: l.Target, State: VerifyRunning, Run: run}
	})
	if err != nil {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		return errors.Join(err, w.Verifier.Stop(cleanup, f, run))
	}
	return &heldError{detail: fmt.Sprintf("auto-accept: the base moved since grading; verifying %s before the push", short(l.Target))}
}

// collectVerify acts on running pre-push verify v once it has written its verdict: satisfied lets
// the push go on (nil), needs revision sends the job back (verifyBounce); either way the run is
// stopped. A run whose terminal ended without a verdict is lost: one stall, and no push of v's
// target. A run still going holds the push, logging nothing.
func (w *Watcher) collectVerify(ctx context.Context, t subject, round int, v LandingVerify) error {
	path := LandingVerdictPath(w.data(), t.ID, v.Target)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		alive, aerr := w.Verifier.Alive(ctx, v.Run)
		if aerr != nil || alive {
			return hold(aerr)
		}
		// It may have written its verdict and exited since the first read.
		if b, err = os.ReadFile(path); errors.Is(err, fs.ErrNotExist) {
			return w.lostVerify(ctx, t, round, v)
		}
	}
	if err != nil {
		return err
	}
	verdict, perr := grade.ParseVerdict(b)
	if err := w.stopVerify(ctx, t, v); err != nil {
		return err
	}
	if perr == nil && verdict.Verdict == grade.Satisfied {
		err := w.updateAuto(t.ID, round, func(a *AutoLand) {
			a.Verify = &LandingVerify{Target: v.Target, State: VerifySatisfied}
			a.State, a.Detail = AutoLanding, ""
		})
		return errors.Join(err, removeVerdict(path))
	}
	feedback := verdict.Feedback
	if perr != nil {
		feedback = "rotor couldn't read the pre-push verify's verdict: " + perr.Error()
	}
	v.State, v.Run, v.Feedback = VerifyFailed, VerifyRun{}, feedback
	if err := w.updateAuto(t.ID, round, func(a *AutoLand) { a.Verify = &v }); err != nil {
		return err
	}
	if err := removeVerdict(path); err != nil {
		return err
	}
	return w.verifyBounce(ctx, t, round, v)
}

// removeVerdict removes a collected pre-push verdict: the record keeps what it said.
func removeVerdict(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// stopRecordedVerify stops the pre-push verify job t's merge record says is running, whatever its
// stay, and marks it stopped: called before anything takes the job out of merging (a conflict
// bounce), so its terminal, landing worktree and slot never outlive the stay.
func (w *Watcher) stopRecordedVerify(ctx context.Context, t subject) error {
	rec, err := loadRecord[MergeRecord](MergeRecordPath(w.data(), t.ID))
	if err != nil || rec.Auto == nil || rec.Auto.Verify == nil || rec.Auto.Verify.Run == (VerifyRun{}) {
		return err
	}
	v := *rec.Auto.Verify
	if err := w.stopVerify(ctx, t, v); err != nil {
		return err
	}
	return w.updateAuto(t.ID, rec.Auto.Round, func(a *AutoLand) {
		a.Verify = &LandingVerify{Target: v.Target, State: VerifyStopped}
	})
}

// lostVerify handles a pre-push verify whose terminal ended without a verdict: it stops what is
// left of it, marks it lost and logs one stall per target. The target isn't pushed.
func (w *Watcher) lostVerify(ctx context.Context, t subject, round int, v LandingVerify) error {
	if err := w.stopVerify(ctx, t, v); err != nil {
		return err
	}
	err := w.updateAuto(t.ID, round, func(a *AutoLand) {
		a.Verify = &LandingVerify{Target: v.Target, State: VerifyLost}
		a.State, a.Detail = AutoVerifying, "verify ended without a verdict"
	})
	if err != nil {
		return err
	}
	data := w.data()
	marker := escalate.StallPrefix + "auto-accept verify of " + v.Target + " "
	logged, err := stallLogged(data, t.ID, marker)
	if err != nil || logged {
		return hold(err)
	}
	_, err = t.move(data, ticket.Merging, marker+"ended without a verdict; rotor won't push this commit (accept it by hand, or it verifies again when the branch or base moves)", change{})
	return hold(err)
}

// stopVerify stops pre-push verify v's run on a rollback context, so a cancelled pass still
// cleans up.
func (w *Watcher) stopVerify(ctx context.Context, t subject, v LandingVerify) error {
	if w.Verifier == nil || v.Run == (VerifyRun{}) {
		return nil
	}
	f, err := w.jobOf(t)
	if err != nil {
		return err
	}
	cleanup, cancel := app.Rollback(ctx)
	defer cancel()
	return w.Verifier.Stop(cleanup, f, v.Run)
}

// verifyBounce sends t back to in-progress with failed pre-push verify v's feedback for its worker,
// like failing PR checks (bounce): an attempt, or failed once max_attempts is used up. The message
// goes once (v.Sent); a rerun after a crash only moves the job.
func (w *Watcher) verifyBounce(ctx context.Context, t subject, round int, v LandingVerify) error {
	data := w.data()
	limit := w.Config.MaxAttempts
	if t.Attempts >= limit {
		_, err := t.move(data, ticket.Failed, fmt.Sprintf("pre-push verify of %s failed after %d attempts (max_attempts %d)",
			short(v.Target), t.Attempts, limit), change{})
		return hold(err)
	}
	n := t.Attempts + 1
	detail := fmt.Sprintf("pre-push verify of %s failed, attempt %d/%d", short(v.Target), n, limit)
	if !v.Sent {
		text := grade.JobChecksFeedback(n, limit, fmt.Sprintf("The default branch moved since your work was graded, so before "+
			"pushing rotor landed %s on it as %s and ran the verify commands there. They failed:\n\n%s\n\nMerge the default "+
			"branch into %s and fix what breaks.", t.Branch, short(v.Target), v.Feedback, t.Branch)) + w.releasedNote(t)
		note, err := w.deliverBounce(ctx, t, text)
		if err != nil {
			return err
		}
		detail += note
		if err := w.updateAuto(t.ID, round, func(a *AutoLand) {
			v.Sent = true
			a.Verify = &v
		}); err != nil {
			return err
		}
	}
	_, err := t.move(data, ticket.InProgress, detail, change{Attempts: n})
	return hold(err)
}

// hold is err, or, when it is nil, a *heldError that holds the push logging nothing.
func hold(err error) error {
	if err != nil {
		return err
	}
	return &heldError{}
}

// jobOf is subject t's job, read again when find didn't keep it.
func (w *Watcher) jobOf(t subject) (*job.Job, error) {
	if t.Job != nil {
		return t.Job, nil
	}
	return job.Find(w.data(), t.ID.Job)
}

// TerminalVerifier is the real Verifier: `rotor grade verify --landing` in a terminal of its own,
// in the job's landing worktree (dispatch.LandingWorktree, made and removed as a review
// worktree), labelled hc.RoleVerifier and hc.LabelJob.
type TerminalVerifier struct {
	D *dispatch.Dispatcher
	// Rotor is the rotor binary (default: this one).
	Rotor string
}

// Start implements Verifier. It closes any verifier terminal the job still has first.
func (v TerminalVerifier) Start(ctx context.Context, f *job.Job, target, verdict string) (VerifyRun, error) {
	d, err := v.D.ForJob(f)
	if err != nil {
		return VerifyRun{}, err
	}
	if err := v.closeOld(ctx, d, f); err != nil {
		return VerifyRun{}, err
	}
	bin := v.Rotor
	if bin == "" {
		if bin, err = os.Executable(); err != nil {
			return VerifyRun{}, fmt.Errorf("find the rotor binary: %w", err)
		}
	}
	path := dispatch.LandingWorktree(d.Config, f.Serial)
	if err := d.AddReviewWorktree(ctx, f, path, target); err != nil {
		return VerifyRun{}, err
	}
	run := VerifyRun{Worktree: path}
	space, _, err := d.Space(ctx)
	if err == nil {
		var term hc.Terminal
		var tab app.Tab
		term, tab, err = app.OpenTerminalTab(ctx, d.App, d.Core, space, LandingTab(f.Serial), hc.RunParams{
			Argv:   append([]string{bin}, grade.LandingVerifyArgs(f.Serial)...),
			Cwd:    path,
			Env:    dispatch.SlotEnv(dispatch.AgentEnv(map[string]string{grade.EnvVerdict: verdict}), d.Config.Data, path),
			Labels: map[string]string{hc.LabelProject: d.Config.Project, hc.LabelRole: hc.RoleVerifier, hc.LabelJob: f.ID()},
		}, app.ShowTimeout(d.ShowTimeout), app.ShowPoll(d.Poll))
		run.Terminal, run.Tab = term.Address, tab.ID
	}
	if err != nil {
		cleanup, cancel := app.Rollback(ctx)
		defer cancel()
		_, rerr := d.RemoveReviewWorktree(cleanup, f, path)
		return VerifyRun{}, errors.Join(fmt.Errorf("start verify: %w", err), rerr)
	}
	return run, nil
}

// closeOld closes job f's verifier terminals, live or finished, with their tabs.
func (v TerminalVerifier) closeOld(ctx context.Context, d *dispatch.Dispatcher, f *job.Job) error {
	terms, err := hc.ListJob(ctx, d.Core, hc.ListParams{All: true, Labels: map[string]string{
		hc.LabelProject: d.Config.Project, hc.LabelRole: hc.RoleVerifier,
	}}, f.ID())
	if err != nil {
		return err
	}
	var errs []error
	for _, term := range terms {
		errs = append(errs, app.CloseTerminalTab(ctx, d.App, d.Core, term.Address, ""))
	}
	return errors.Join(errs...)
}

// Alive implements Verifier: a terminal the core no longer knows, or one that finished, isn't.
func (v TerminalVerifier) Alive(ctx context.Context, run VerifyRun) (bool, error) {
	if run.Terminal == "" {
		return false, nil
	}
	term, err := v.D.Core.Get(ctx, run.Terminal)
	if hc.IsKind(err, hc.KindNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return term.State != hc.StateFinished, nil
}

// Stop implements Verifier.
func (v TerminalVerifier) Stop(ctx context.Context, f *job.Job, run VerifyRun) error {
	var errs []error
	if run.Terminal != "" || run.Tab != "" {
		errs = append(errs, app.CloseTerminalTab(ctx, v.D.App, v.D.Core, run.Terminal, run.Tab))
	}
	if run.Worktree != "" {
		_, err := v.D.RemoveReviewWorktree(ctx, f, run.Worktree)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
