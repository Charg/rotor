package merge

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// Auto-accept states (AutoLand.State): what the last pass of an auto-accept (local_accept auto)
// found for a job in merging.
const (
	// AutoLanding: nothing stops it; it lands on this pass or the next.
	AutoLanding = "landing"
	// AutoBusy: the main checkout is dirty, off the default branch, or has commits the remote
	// lacks; it waits, retrying every pass (Detail says why).
	AutoBusy = "busy"
	// AutoVerifying: the base moved since grading, so verify runs on the target before the push.
	AutoVerifying = "verifying"
	// AutoRetrying: the remote moved under the push; the next pass builds on its new tip.
	AutoRetrying = "retrying"
	// AutoPushFailed: the remote refused the push (Detail, git's error); the same target isn't
	// pushed again.
	AutoPushFailed = "push failed"
	// AutoUnapproved: the branch's tip isn't the commit that was approved (or, with no approving
	// report, graded satisfied): commits came after it. Nothing lands until the job is graded and
	// reviewed again or a person accepts it.
	AutoUnapproved = "unapproved"
)

// AutoLand is the merge record's progress of an auto-accept (local_accept auto) in one stay in
// merging (Round, see mergingRound). Every field is rewritten only when it changes.
type AutoLand struct {
	Round int `json:"round"`
	// State is one of the Auto* states; Detail says more (the busy checkout's reason, the
	// push's error), first line only.
	State  string `json:"state,omitempty"`
	Detail string `json:"detail,omitempty"`
	// BusySince is the first pass of the current busy spell (AutoBusy), zero while not busy: the
	// stall clock.
	BusySince time.Time `json:"busy_since,omitzero"`
	// BusyLogged: the wait for the main checkout was logged in this stay.
	BusyLogged bool `json:"busy_logged,omitempty"`
	// PushFailed is the target whose push the remote refused (AutoPushFailed): it isn't pushed
	// again; a new target (the branch or the base moved) is.
	PushFailed string `json:"push_failed,omitempty"`
	// Verify is the pre-push verify of the last target that needed one (verifyGate).
	Verify *LandingVerify `json:"verify,omitempty"`
}

// heldError stops an auto-accept at its push gate (prePush) with nothing pushed or moved; detail,
// when not "", goes in the event log.
type heldError struct{ detail string }

func (e *heldError) Error() string { return "held: " + e.detail }

// autoLand lands merging job t itself (local_accept auto) through the local accept's own landing
// (mergeLocal, merge commits confirmed), with its push gated by prePush, and handles what stops
// it:
//
//   - a busy main checkout (*DirtyError, *BranchError, *BaseAheadError): it waits, retrying every
//     pass, and logs the wait once per stay; after stall_after from the first busy pass it logs one
//     stall (escalate.StallPrefix) per branch tip for mgmt;
//   - a moved remote (*RemoteMovedError): nothing landed, the next pass retries;
//   - any other refused push (*PushError): one stall per target with git's error, and that target
//     isn't pushed again (prePush);
//   - a conflict: recorded by the landing, and the job goes back to its worker (localConflict);
//   - a branch tip that isn't the approved commit (approvedTip, checked before the fetch and again
//     at the push gate on the tip the landing was built from): it holds (AutoUnapproved) and logs
//     one stall per tip; nothing lands until the job is approved again or a person accepts it.
//
// It returns a detail for the event log, "" when nothing new happened or the job moved (the
// transition logs itself).
func (w *Watcher) autoLand(ctx context.Context, t subject, target Target) (string, error) {
	data := w.data()
	round, err := mergingRound(data, t.ID)
	if err != nil {
		return "", err
	}
	tip, err := w.Git.Rev(ctx, w.Config.Root, "refs/heads/"+t.Branch)
	if err != nil {
		return "", fmt.Errorf("find %s's tip: %w", t.Branch, err)
	}
	// Checked before the fetch to spare it, and again at the push gate (prePush) on the tip the
	// landing was built from, since the worker may commit in between.
	if ok, err := w.approvedTip(t, round, strings.TrimSpace(tip)); err != nil || !ok {
		return "", errors.Join(err, w.notBusy(t.ID, round))
	}
	gate := func(ctx context.Context, t subject, m LocalMerge, l Landing) error {
		return w.prePush(ctx, t, round, m, l)
	}
	_, err = mergeLocal(ctx, w.Git, w.Config, t.ID, true, gate)
	if busy(err) {
		return w.autoBusy(ctx, t, round, err)
	}
	if err := w.notBusy(t.ID, round); err != nil {
		return "", err
	}
	if held, ok := errors.AsType[*heldError](err); ok {
		return held.detail, nil
	}
	if _, ok := errors.AsType[*RemoteMovedError](err); ok {
		set := func(a *AutoLand) { a.State, a.Detail = AutoRetrying, err.Error() }
		if err := w.updateAuto(t.ID, round, set); err != nil {
			return "", err
		}
		return fmt.Sprintf("auto-accept: %s/%s moved before the push; nothing landed, retrying", target.Remote, target.Base), nil
	}
	if pe, ok := errors.AsType[*PushError](err); ok {
		return "", w.autoPushFailed(t, round, pe)
	}
	if _, ok := errors.AsType[*LocalConflictError](err); ok {
		_, err := w.localConflict(ctx, t, target)
		return "", err
	}
	return "", err
}

// notBusy ends job id's busy spell, if any: any pass the main checkout didn't stop resets the
// stall clock (AutoLand.BusySince).
func (w *Watcher) notBusy(id ticket.ID, round int) error {
	return w.updateAuto(id, round, func(a *AutoLand) { a.BusySince = time.Time{} })
}

// approvedTip reports whether job t's branch tip is the commit a person's absence may land: the
// approving review report's SHA (review.LoadReport, approved), else the head grading last found
// satisfied (grade.LoadGradedHead), which covers a job not code reviewed and one whose review a
// person waived. A worker stays live in merging, so a commit it adds after approval is never
// pushed unattended: on a mismatch the job holds (AutoUnapproved) and logs one stall per tip.
func (w *Watcher) approvedTip(t subject, round int, tip string) (bool, error) {
	data := w.data()
	rep, ok, err := review.LoadReport(data, t.ID.Job)
	if err != nil {
		return false, err
	}
	if ok && rep.Verdict == review.Approved && rep.SHA == tip {
		return true, nil
	}
	graded, err := grade.LoadGradedHead(data, t.ID.Job)
	if err != nil || graded == tip {
		return err == nil, err
	}
	approved := graded
	if ok && rep.Verdict == review.Approved && rep.SHA != "" {
		approved = rep.SHA
	}
	why := fmt.Sprintf("%s's tip %s isn't the approved commit %s", t.Branch, short(tip), short(approved))
	if approved == "" {
		why = fmt.Sprintf("%s's tip %s has no approval or satisfied grade on record", t.Branch, short(tip))
	}
	if err := w.updateAuto(t.ID, round, func(a *AutoLand) { a.State, a.Detail = AutoUnapproved, why }); err != nil {
		return false, err
	}
	marker := escalate.StallPrefix + "auto-accept of " + tip + " "
	logged, err := stallLogged(data, t.ID, marker)
	if err != nil || logged {
		return false, err
	}
	_, err = t.move(data, ticket.Merging, marker+"held: "+why+"; nothing lands until the job is graded and reviewed again (send it back) or a person accepts it", change{})
	return false, err
}

// busy reports whether err says the main checkout can't take a landing now: uncommitted changes,
// another branch or a detached HEAD, or a default branch with commits its remote lacks.
func busy(err error) bool {
	if _, ok := errors.AsType[*DirtyError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*BranchError](err); ok {
		return true
	}
	_, ok := errors.AsType[*BaseAheadError](err)
	return ok
}

// autoBusy handles an auto-accept the main checkout stopped (cause): it starts the stall clock on
// the first busy pass, returns the wait's detail once per stay, and once the clock reaches
// stall_after logs one stall per branch tip.
func (w *Watcher) autoBusy(ctx context.Context, t subject, round int, cause error) (string, error) {
	data := w.data()
	now := w.now()
	var since time.Time
	var detail string
	err := w.updateAuto(t.ID, round, func(a *AutoLand) {
		if a.BusySince.IsZero() {
			a.BusySince = now
		}
		a.State, a.Detail, since = AutoBusy, firstLine(cause.Error()), a.BusySince
		if !a.BusyLogged {
			a.BusyLogged = true
			detail = "auto-accept waits for the main checkout: " + cause.Error()
		}
	})
	if err != nil {
		return "", err
	}
	if now.Sub(since) < w.Config.StallAfter {
		return detail, nil
	}
	tip, err := w.Git.Rev(ctx, w.Config.Root, "refs/heads/"+t.Branch)
	if err != nil {
		return detail, err
	}
	marker := escalate.StallPrefix + "auto-accept of " + t.Branch + " at " + tip + " "
	logged, err := stallLogged(data, t.ID, marker)
	if err != nil || logged {
		return detail, err
	}
	_, err = t.move(data, ticket.Merging, fmt.Sprintf("%swaiting for the main checkout for %s since %s: %s",
		marker, w.Config.StallAfter, since.Format(time.RFC3339), firstLine(cause.Error())), change{})
	return detail, err
}

// autoPushFailed records the refused push pe of t (AutoPushFailed) and logs one stall per target
// with git's error.
func (w *Watcher) autoPushFailed(t subject, round int, pe *PushError) error {
	why := firstLine(pe.Err.Error())
	err := w.updateAuto(t.ID, round, func(a *AutoLand) {
		a.State, a.Detail, a.PushFailed = AutoPushFailed, why, pe.Target
	})
	if err != nil {
		return err
	}
	data := w.data()
	marker := escalate.StallPrefix + "auto-accept push of " + pe.Target + " "
	logged, err := stallLogged(data, t.ID, marker)
	if err != nil || logged {
		return err
	}
	_, err = t.move(data, ticket.Merging, fmt.Sprintf("%sto %s/%s failed: %s; nothing landed, and rotor won't push this commit again (accept it by hand once fixed, or it retries when the branch or base moves)",
		marker, pe.Remote, pe.Base, why), change{})
	return err
}

// prePush is an auto-accept's push gate: a target whose push was refused before isn't pushed
// again (held, nothing logged); one built on a base that moved since grading is pushed only after
// its pre-push verify is satisfied (verifyGate); otherwise the job is landing.
func (w *Watcher) prePush(ctx context.Context, t subject, round int, _ LocalMerge, l Landing) error {
	var a AutoLand
	err := w.updateAuto(t.ID, round, func(cur *AutoLand) { a = *cur })
	if err != nil {
		return err
	}
	if a.PushFailed == l.Target {
		return &heldError{}
	}
	if ok, err := w.approvedTip(t, round, l.BranchTip); err != nil || !ok {
		return hold(err)
	}
	if err := w.verifyGate(ctx, t, round, a, l); err != nil {
		return err
	}
	return w.updateAuto(t.ID, round, func(a *AutoLand) { a.State, a.Detail = AutoLanding, "" })
}

// updateAuto applies fn to job id's auto-accept progress for stay round (a fresh one when the
// record's is of another stay) and saves the merge record only when it changed.
func (w *Watcher) updateAuto(id ticket.ID, round int, fn func(*AutoLand)) error {
	path := MergeRecordPath(w.data(), id)
	rec, err := loadRecord[MergeRecord](path)
	if err != nil {
		return err
	}
	a := AutoLand{Round: round}
	if rec.Auto != nil && rec.Auto.Round == round {
		a = *rec.Auto
	}
	fn(&a)
	if rec.Auto != nil && reflect.DeepEqual(*rec.Auto, a) {
		return nil
	}
	rec.Auto = &a
	return saveRecord(path, rec)
}
