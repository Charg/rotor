package ship

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
	"github.com/Charg/rotor/internal/touches"
)

// PreviewDecision is NextPreview's answer: Nothing, Build of SHA, or Skip of SHA.
type PreviewDecision = Decision

// NextPreview decides what a merging job's preview needs, its record rec and its branch at head.
// changed are the files of the job's diff against its base, nil when they aren't known (then when
// filters nothing); when are the repo's [preview] when globs. Nothing starts while a build runs; a
// person's request rebuilds the head; a head built, skipped or failed (and not yet sent back) is
// never built again on its own, and a failed head that was sent back is built again (the job came
// back to merging at it).
func NextPreview(rec preview.Record, head string, changed, when []string) PreviewDecision {
	a := rec.Attempt
	switch {
	case head == "" || rec.Building():
		return Decision{}
	case rec.Request != nil:
		return Decision{Step: Build, SHA: head, Reason: "requested"}
	case a != nil && a.SHA == head && (a.Outcome != preview.Failed || !a.Bounced):
		return Decision{}
	}
	if len(when) > 0 && changed != nil && !slices.ContainsFunc(changed, func(f string) bool {
		return slices.ContainsFunc(when, func(g string) bool { return touches.Match(g, f) })
	}) {
		return Decision{Step: Skip, SHA: head, Reason: "no change matches when"}
	}
	switch {
	case a != nil && a.SHA == head:
		return Decision{Step: Build, SHA: head, Reason: "back in merging"}
	case a != nil:
		return Decision{Step: Build, SHA: head, Reason: "new head"}
	}
	return Decision{Step: Build, SHA: head, Reason: "entered merging"}
}

// needsPreviewChanged reports whether NextPreview reads changed for rec at head.
func needsPreviewChanged(rec preview.Record, head string) bool {
	a := rec.Attempt
	return head != "" && !rec.Building() && rec.Request == nil && (a == nil || a.SHA != head || (a.Outcome == preview.Failed && a.Bounced))
}

// PreviewDeliveryDue reports whether rec's pending delivery is due at now and not being tried.
func PreviewDeliveryDue(rec preview.Record, now time.Time) bool {
	d := rec.Delivery
	return d != nil && d.Started.IsZero() && !now.Before(d.Next)
}

// SkipPreview records job id's head sha as needing no preview (NextPreview's Skip), unless a
// build runs, and logs it.
func SkipPreview(data string, id ticket.ID, repo, sha, reason string, now time.Time) error {
	skipped := false
	_, err := preview.Update(data, id, func(r *preview.Record) error {
		if r.Building() || (r.Attempt != nil && r.Attempt.SHA == sha && r.Attempt.Outcome == preview.Skipped) {
			return nil
		}
		r.Repo = repo
		r.Attempt = &preview.Attempt{SHA: sha, Outcome: preview.Skipped, Started: now.UTC(), Ended: now.UTC(), Tail: reason}
		skipped = true
		return nil
	})
	if err != nil || !skipped {
		return err
	}
	return preview.Log(data, id, "skipped "+short(sha)+": "+reason)
}

// MarkPreviewLost ends job id's preview build or delivery that a pass found ended without a
// result (its process gone: the lane free and no live previewer terminal, StartingFor after it
// started). A build is cleared so the next pass builds the head again, until MaxLostStarts in a row
// fail it (which sends the job back); a delivery counts a failed try. It logs the outcome.
func MarkPreviewLost(data string, id ticket.ID, now time.Time) error {
	var detail string
	_, err := preview.Update(data, id, func(r *preview.Record) error {
		now := now.UTC()
		if r.Building() {
			sha := r.Attempt.SHA
			r.LostStarts++
			if r.LostStarts < MaxLostStarts {
				detail = "build of " + short(sha) + " ended without a result; trying again"
				r.Attempt = nil
				return nil
			}
			r.Attempt.Outcome, r.Attempt.Ended, r.LostStarts = preview.Failed, now, 0
			r.Attempt.Tail = fmt.Sprintf("its previewer terminal ended %d times in a row without a result: run rotor ship run --job %s --sha %s by hand to see why",
				MaxLostStarts, id, sha)
			r.Request = nil
			detail = "build of " + short(sha) + " failed: " + r.Attempt.Tail
		}
		if r.Delivering() {
			failPreviewDelivery(r.Delivery, now, "the delivery ended without a result (its terminal is gone)")
			detail = fmt.Sprintf("delivery of %s failed (try %d, next at %s): %s", short(r.Delivery.SHA), r.Delivery.Attempts,
				r.Delivery.Next.Local().Format(time.TimeOnly), r.Delivery.Error)
		}
		return nil
	})
	if err != nil || detail == "" {
		return err
	}
	return preview.Log(data, id, detail)
}

// failPreviewDelivery counts a failed try of d at now, why: its next try backs off (Backoff).
func failPreviewDelivery(d *preview.Delivery, now time.Time, why string) {
	d.Started, d.Terminal = time.Time{}, ""
	d.Attempts++
	if d.FirstFailure.IsZero() {
		d.FirstFailure = now
	}
	d.Next, d.Error = now.Add(Backoff(d.Attempts)), why
}

// PreviewGit is what a Previewer asks git (gitx.Git does it).
type PreviewGit interface {
	Rev(ctx context.Context, dir, ref string) (string, error)
}

// ErrHeadMoved: the job's worktree is no longer at the head a preview build was asked for.
var ErrHeadMoved = errors.New("the job's head moved")

// Previewer builds and delivers one job's preview, in the job's worktree, through the project's
// build lane.
type Previewer struct {
	// Config is the job's repo's config (config.Config.ForRepo).
	Config config.Config
	Target preview.Target
	Git    PreviewGit
	// Run runs a command (default HookRunner).
	Run Runner
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Out hears the commands' output and what the Previewer does (default nowhere).
	Out io.Writer
	// LaneWait is how long to wait for the lane (default DefaultLaneWait).
	LaneWait time.Duration
}

func (p Previewer) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

func (p Previewer) out() io.Writer {
	if p.Out != nil {
		return p.Out
	}
	return io.Discard
}

func (p Previewer) run(ctx context.Context, dir string, env map[string]string, command string) error {
	run := p.Run
	if run == nil {
		run = HookRunner
	}
	return run(ctx, dir, env, command, p.Config.Preview.Timeout, p.out())
}

func (p Previewer) data() string  { return p.Config.Data }
func (p Previewer) id() ticket.ID { return p.Target.ID }

func (p Previewer) lane(ctx context.Context) (func(), error) {
	wait := p.LaneWait
	if wait <= 0 {
		wait = DefaultLaneWait
	}
	return acquireLane(ctx, p.data(), wait)
}

// Build builds the job's preview at sha in its worktree and returns the attempt as it ended: its
// build commands run with preview.Env, their $ROTOR_ARTIFACTS a fresh preview.StagingDir renamed
// over preview.ArtifactsDir (the previous head's build) only once they passed, an empty one failing
// the build. A built preview's delivery is queued, replacing a pending one. A failed build is an
// attempt with Outcome Failed, not an error. err is ErrBusy while the lane is taken, ErrHeadMoved
// when the worktree is no longer at sha (the attempt is cleared, so the next pass builds the new
// head), or a failure to read or write the record.
func (p Previewer) Build(ctx context.Context, sha string) (preview.Attempt, error) {
	if !p.Config.Preview.Enabled() {
		return preview.Attempt{}, fmt.Errorf("repo %s: previews are off: no [preview] build in %s", p.Config.Repo, config.FileName)
	}
	release, err := p.lane(ctx)
	if err != nil {
		return preview.Attempt{}, err
	}
	defer release()
	if at, err := p.Git.Rev(ctx, p.Target.Worktree, "HEAD"); err == nil && at != sha {
		_, uerr := preview.Update(p.data(), p.id(), func(r *preview.Record) error {
			if r.Building() && r.Attempt.SHA == sha {
				r.Attempt = nil
			}
			return nil
		})
		lerr := preview.Log(p.data(), p.id(), "head moved from "+short(sha)+" to "+short(at)+" before its build; building the new head next")
		return preview.Attempt{}, errors.Join(fmt.Errorf("%w: %s is at %s, not %s", ErrHeadMoved, p.Target.Worktree, short(at), short(sha)), uerr, lerr)
	}
	var a preview.Attempt
	if _, err = preview.Update(p.data(), p.id(), func(r *preview.Record) error {
		a = preview.Attempt{SHA: sha, Outcome: preview.Building, Started: p.now(), Ran: true}
		if r.Building() && r.Attempt.SHA == sha {
			a.Started, a.Terminal = r.Attempt.Started, r.Attempt.Terminal
		}
		r.Repo, r.Attempt, r.Request = p.Config.Repo, &a, nil
		return nil
	}); err != nil {
		return a, err
	}
	fmt.Fprintf(p.out(), "building the preview of %s at %s in %s\n", p.id(), short(sha), p.Target.Worktree)
	tail := p.build(ctx, sha)
	a.Ended = p.now()
	if tail != "" {
		a.Outcome, a.Tail = preview.Failed, tail
		fmt.Fprintf(p.out(), "preview build failed: %s\n", tail)
	} else {
		a.Outcome = preview.Built
		fmt.Fprintf(p.out(), "built the preview at %s\n", short(sha))
	}
	if _, err = preview.Update(p.data(), p.id(), func(r *preview.Record) error {
		r.Attempt, r.LostStarts = &a, 0
		if a.Outcome != preview.Built {
			return nil
		}
		r.Built, r.BuiltAt = sha, a.Ended
		if len(p.Config.Preview.Deliver) > 0 {
			r.Delivery = &preview.Delivery{SHA: sha}
		}
		return nil
	}); err != nil {
		return a, err
	}
	if a.Outcome != preview.Built {
		return a, preview.Log(p.data(), p.id(), "build of "+short(sha)+" failed: "+firstLine(a.Tail))
	}
	return a, preview.Log(p.data(), p.id(), "built "+short(sha))
}

// build runs the preview build commands at sha and checks the artifacts. It returns why the
// build failed, with its output's tail, or "" when it was built.
func (p Previewer) build(ctx context.Context, sha string) string {
	if st, err := os.Stat(p.Target.Worktree); err != nil || !st.IsDir() {
		return "the job's worktree " + p.Target.Worktree + " is gone"
	}
	dir, stage := preview.ArtifactsDir(p.Config, p.id()), preview.StagingDir(p.Config, p.id())
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.RemoveAll(stage); err != nil {
		return "artifacts: " + err.Error()
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "artifacts: " + err.Error()
	}
	env := preview.Env(p.Config, p.Target, sha)
	env[preview.EnvArtifacts] = stage
	for _, c := range p.Config.Preview.Build {
		if err := p.run(ctx, p.Target.Worktree, env, c); err != nil {
			return failure(c, err)
		}
	}
	entries, err := os.ReadDir(stage)
	switch {
	case err != nil:
		return "artifacts: " + err.Error()
	case len(entries) == 0:
		return "the build left $" + preview.EnvArtifacts + " empty: copy what it makes into it"
	}
	// Only the current head's build is kept: it replaces the previous head's.
	if err := os.RemoveAll(dir); err != nil {
		return "artifacts: " + err.Error()
	}
	if err := os.Rename(stage, dir); err != nil {
		return "artifacts: " + err.Error()
	}
	return ""
}

// Deliver runs [preview] deliver over the job's built preview at sha ("" the pending delivery's)
// and returns the delivery as it ended (nil once delivered). A failed delivery sets its next try
// (Backoff) and is returned with the failure; err is also ErrBusy while the lane is taken,
// ErrNotKept when sha isn't the build the job keeps, and a failure to read or write the record.
func (p Previewer) Deliver(ctx context.Context, sha string) (*preview.Delivery, error) {
	if len(p.Config.Preview.Deliver) == 0 {
		return nil, fmt.Errorf("repo %s: no [preview] deliver in %s", p.Config.Repo, config.FileName)
	}
	release, err := p.lane(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if _, err = preview.Update(p.data(), p.id(), func(r *preview.Record) error {
		if sha == "" {
			if r.Delivery == nil {
				return errors.New("no delivery pending")
			}
			sha = r.Delivery.SHA
		}
		if r.Built != sha {
			return fmt.Errorf("%w: job %s's preview of %s (kept: %s)", ErrNotKept, p.id(), short(sha), cmp.Or(short(r.Built), "none"))
		}
		if r.Delivery == nil || r.Delivery.SHA != sha {
			r.Delivery = &preview.Delivery{SHA: sha}
		}
		if r.Delivery.Started.IsZero() {
			r.Delivery.Started = p.now()
		}
		return nil
	}); err != nil {
		return nil, err
	}
	fmt.Fprintf(p.out(), "delivering the preview of %s at %s\n", p.id(), short(sha))
	dir := p.Target.Worktree
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		dir = preview.ArtifactsDir(p.Config, p.id())
	}
	env := preview.Env(p.Config, p.Target, sha)
	var tail string
	for _, c := range p.Config.Preview.Deliver {
		if err := p.run(ctx, dir, env, c); err != nil {
			tail = failure(c, err)
			break
		}
	}
	now := p.now()
	var d *preview.Delivery
	if _, err = preview.Update(p.data(), p.id(), func(r *preview.Record) error {
		if tail == "" {
			r.Delivered, r.DeliveredAt = sha, now
			if r.Delivery != nil && r.Delivery.SHA == sha {
				r.Delivery = nil
			}
			return nil
		}
		if r.Delivery == nil || r.Delivery.SHA != sha {
			return nil // a newer build replaced it
		}
		failPreviewDelivery(r.Delivery, now, tail)
		c := *r.Delivery
		d = &c
		return nil
	}); err != nil {
		return d, err
	}
	if tail != "" {
		fmt.Fprintf(p.out(), "delivery failed: %s\n", tail)
		detail := "delivery of " + short(sha) + " failed: " + firstLine(tail)
		if d != nil {
			detail = fmt.Sprintf("delivery of %s failed (try %d, next at %s): %s", short(sha), d.Attempts, d.Next.Local().Format(time.TimeOnly), firstLine(tail))
		}
		return d, errors.Join(errors.New("deliver the preview at "+short(sha)+": "+tail), preview.Log(p.data(), p.id(), detail))
	}
	fmt.Fprintf(p.out(), "delivered %s\n", short(sha))
	return nil, preview.Log(p.data(), p.id(), "delivered "+short(sha))
}
