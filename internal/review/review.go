// Package review takes a satisfied ticket, or feature, from review to done according to
// merge_policy. A feature (given as its ticket.FeatureID) goes through review as a ticket does,
// with one PR for the whole feature: titled after the feature, its body lists each ticket with its
// commits (FeatureBody).
//
// With merge_policy pr or auto, Watcher (the reconciler's review hook) pushes the ticket's branch,
// opens a PR for it (or adopts the one already open for that head branch), enables auto-merge for
// auto when doctor's safety check passes, and then polls the PR: merged → done, closed → failed,
// and while it is open, required checks that fail even after one rerun send the ticket back to its
// worker (in-progress), counted against max_attempts.
// With merge_policy local, or pr/auto in a repository with no remote, the ticket waits in review
// until a person accepts it, and MergeLocal merges its branch into the default branch in the main
// checkout. The reconciler reaps done tickets afterwards.
package review

import (
	"context"
	"fmt"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/gitx"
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

// subject is what goes through review: a ticket, or a feature given as its ticket.FeatureID.
type subject struct {
	ID       ticket.ID
	Title    string
	Branch   string // recorded, else the one dispatch would cut
	PR       string
	Worker   string
	Attempts int
	// Ticket or Feature is the subject itself.
	Ticket  *ticket.Ticket
	Feature *feature.Feature
}

// noun is "ticket" or "feature".
func (s subject) noun() string {
	if s.Feature != nil {
		return "feature"
	}
	return "ticket"
}

// mergeCmd is the command that accepts the subject locally.
func (s subject) mergeCmd() string { return "rotor " + s.noun() + " merge " + s.ID.String() }

// find loads a ticket or feature and checks it is in review.
func find(cfg config.Config, id ticket.ID) (subject, error) {
	var s subject
	if id.IsFeature() {
		f, err := feature.Find(cfg.Root, id.Feature)
		if err != nil {
			return s, err
		}
		s = subject{ID: id, Title: f.Title(), Branch: or(f.Branch, dispatch.FeaturePlanFor(cfg, f).Branch),
			PR: f.PR, Worker: f.Worker, Attempts: f.Attempts, Feature: f}
		if f.Status != ticket.Review {
			return s, fmt.Errorf("feature %s is %s, not %s", f.ID(), f.Status, ticket.Review)
		}
		return s, nil
	}
	t, err := ticket.Find(cfg.Root, id)
	if err != nil {
		return s, err
	}
	s = subject{ID: id, Title: t.Title, Branch: or(t.Branch, dispatch.PlanFor(cfg, t).Branch),
		PR: t.PR, Worker: t.Worker, Attempts: t.Attempts, Ticket: t}
	if t.Status != ticket.Review {
		return s, fmt.Errorf("ticket %s is %s, not %s", id, t.Status, ticket.Review)
	}
	return s, nil
}

// change is an edit to make with a move: a new PR (when PR is set) and attempt count (when
// Attempts is above 0).
type change struct {
	PR       *string
	Attempts int
}

// move moves the subject out of review to status to (to == review updates it in place), with the
// change applied, logging detail. It returns the logged event.
func (s subject) move(root string, to ticket.Status, detail string, c change) (events.Event, error) {
	if s.Feature != nil {
		edit := func(f *feature.Feature) error {
			if c.PR != nil {
				f.SetPR(*c.PR)
			}
			if c.Attempts > 0 {
				f.SetAttempts(c.Attempts)
			}
			return nil
		}
		if to == ticket.Review {
			_, ev, err := feature.Update(root, s.ID.Feature, ticket.Review, ticket.Rotor, detail, edit)
			return ev, err
		}
		_, ev, err := feature.Transition(root, feature.Request{
			Serial: s.ID.Feature, From: ticket.Review, To: to, Actor: ticket.Rotor, Detail: detail, Edit: edit,
		})
		return ev, err
	}
	edit := func(t *ticket.Ticket) error {
		if c.PR != nil {
			t.SetPR(*c.PR)
		}
		if c.Attempts > 0 {
			t.SetAttempts(c.Attempts)
		}
		return nil
	}
	if to == ticket.Review {
		_, ev, err := ticket.Update(root, s.ID, ticket.Review, ticket.Rotor, detail, edit)
		return ev, err
	}
	_, ev, err := ticket.Transition(root, ticket.Request{
		ID: s.ID, From: ticket.Review, To: to, Actor: ticket.Rotor, Detail: detail, Edit: edit,
	})
	return ev, err
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
