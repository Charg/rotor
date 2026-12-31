package ship

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

// PreviewFacts is what a pass knows of one job's preview: a merging job of a repo with [preview]
// on, or any job whose preview build or delivery is under way.
type PreviewFacts struct {
	ID   ticket.ID
	Repo string
	// Merging says the job is in merging: only then does it get a build or a delivery.
	Merging bool
	// When are the repo's [preview] when globs.
	When []string
	// Head is the job's branch head; Record its preview record.
	Head   string
	Record preview.Record
	// Changed are the files of the job's diff against its base, gathered only with When set and
	// NextPreview reading them; nil when unknown.
	Changed []string
	// Err is why the facts couldn't be read; a pass then does nothing for the job.
	Err string
}

// ObservePreview gathers job f's PreviewFacts, rc its repo's config.
func (h *Hook) ObservePreview(ctx context.Context, rc config.Config, f *job.Job) PreviewFacts {
	id := ticket.JobID(f.Serial)
	pf := PreviewFacts{ID: id, Repo: rc.Repo, Merging: f.Status == ticket.Merging, When: rc.Preview.When}
	var err error
	if pf.Record, err = preview.Load(h.data(), id); err != nil {
		pf.Err = err.Error()
		return pf
	}
	if !pf.Merging {
		return pf
	}
	ref := "refs/heads/" + cmp.Or(f.Branch, dispatch.JobPlanFor(rc, f).Branch)
	if pf.Head, err = h.git().Rev(ctx, rc.Root, ref); err != nil {
		pf.Err = "the job's branch head: " + err.Error()
		return pf
	}
	if len(pf.When) > 0 && needsPreviewChanged(pf.Record, pf.Head) {
		if base := h.base(ctx, rc); base != "" {
			if changed, err := h.git().DiffFiles(ctx, rc.Root, base, ref); err == nil {
				pf.Changed = append([]string{}, changed...)
			}
		}
	}
	return pf
}

// base is the ref rc's job branches are diffed against: <remote>/<default>, or the default branch
// without a remote; "" when git can't tell.
func (h *Hook) base(ctx context.Context, rc config.Config) string {
	g := h.git()
	remote, err := g.Remote(ctx, rc.Root)
	if err != nil {
		return ""
	}
	def, err := g.DefaultBranch(ctx, rc.Root, remote)
	if err != nil || def == "" {
		return ""
	}
	if remote == "" {
		return "refs/heads/" + def
	}
	return "refs/remotes/" + remote + "/" + def
}

// PreviewTab is the app tab of job id's previewer terminal.
func PreviewTab(id ticket.ID) string { return "preview-" + id.String() }

// StartPreview starts a build of job id's preview at sha (or, with deliver, the delivery of its
// built preview at sha) in a terminal of its own running rotor ship run --job, after claiming it
// in the job's preview record so neither a second pass nor a restart starts it again. It fails
// with ErrBusy while the lane is taken or a previewer of the job is live.
func (h *Hook) StartPreview(ctx context.Context, id ticket.ID, sha string, deliver bool) error {
	data := h.data()
	f, err := job.Find(data, id.Job)
	if err != nil {
		return err
	}
	rc, err := h.D.Config.ForRepo(f.Repo)
	if err != nil {
		return err
	}
	bin := h.Rotor
	if bin == "" {
		if bin, err = os.Executable(); err != nil {
			return fmt.Errorf("find the rotor binary: %w", err)
		}
	}
	if busy, err := h.LaneBusy(); err != nil || busy {
		return cmp.Or(err, ErrBusy)
	}
	labels := map[string]string{hc.LabelProject: h.D.Config.Project, hc.LabelRole: hc.RolePreviewer, hc.LabelPreview: id.String()}
	terms, err := h.D.Core.List(ctx, hc.ListParams{All: true, Labels: labels})
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range terms {
		if t.Previews(id.String()) {
			return fmt.Errorf("job %s: %w in terminal %s", id, ErrBusy, t.Address)
		}
		errs = append(errs, app.CloseTerminalTab(ctx, h.D.App, h.D.Core, t.Address, ""))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	now := h.now()
	var old preview.Record
	if _, err := preview.Update(data, id, func(r *preview.Record) error {
		old = *r
		return claimPreview(r, rc.Repo, sha, deliver, now)
	}); err != nil {
		return err
	}
	argv := []string{bin, "ship", "run", "--job", id.String(), "--sha", sha}
	if deliver {
		argv = []string{bin, "ship", "run", "--job", id.String(), "--deliver", sha}
	}
	labels[hc.LabelRepo] = rc.Repo
	space, _, err := h.D.Space(ctx)
	var term hc.Terminal
	if err == nil {
		term, _, err = app.OpenTerminalTab(ctx, h.D.App, h.D.Core, space, PreviewTab(id), hc.RunParams{
			Argv: argv, Cwd: rc.Root, Env: dispatch.AgentEnv(nil), Labels: labels,
		}, app.ShowTimeout(h.D.ShowTimeout), app.ShowPoll(h.D.Poll))
	}
	if err != nil {
		_, rerr := preview.Update(data, id, func(r *preview.Record) error {
			unclaimPreview(r, old, sha, deliver, now)
			return nil
		})
		return errors.Join(fmt.Errorf("job %s: start the previewer terminal: %w", id, err), rerr)
	}
	_, err = preview.Update(data, id, func(r *preview.Record) error {
		switch {
		case !deliver && r.Building() && r.Attempt.SHA == sha && r.Attempt.Started.Equal(now):
			r.Attempt.Terminal = term.Address
		case deliver && r.Delivering() && r.Delivery.SHA == sha && r.Delivery.Started.Equal(now):
			r.Delivery.Terminal = term.Address
		}
		return nil
	})
	return err
}

// claimPreview marks a preview build of sha (or its delivery) as started at now in r.
func claimPreview(r *preview.Record, repo, sha string, deliver bool, now time.Time) error {
	if r.Building() {
		return fmt.Errorf("%w: building %s", ErrBusy, short(r.Attempt.SHA))
	}
	if r.Delivering() {
		return fmt.Errorf("%w: delivering %s", ErrBusy, short(r.Delivery.SHA))
	}
	r.Repo = repo
	if !deliver {
		// The request stays until the build runs (Previewer.Build clears it).
		r.Attempt = &preview.Attempt{SHA: sha, Outcome: preview.Building, Started: now}
		return nil
	}
	if r.Built != sha {
		return fmt.Errorf("%w: preview of %s (kept: %s)", ErrNotKept, short(sha), cmp.Or(short(r.Built), "none"))
	}
	if r.Delivery == nil || r.Delivery.SHA != sha {
		r.Delivery = &preview.Delivery{SHA: sha}
	}
	r.Delivery.Started = now
	return nil
}

// unclaimPreview puts back what claimPreview changed, once a start failed, unless the record moved
// on since.
func unclaimPreview(r *preview.Record, old preview.Record, sha string, deliver bool, now time.Time) {
	switch {
	case !deliver && r.Building() && r.Attempt.SHA == sha && r.Attempt.Started.Equal(now):
		r.Attempt = old.Attempt
	case deliver && r.Delivery != nil && r.Delivery.SHA == sha && r.Delivery.Started.Equal(now):
		r.Delivery = old.Delivery
	}
}
