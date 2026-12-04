// Package review takes a satisfied feature from review to done according to merge_policy, with one
// PR for the whole feature: titled after the feature, its body lists each ticket with its commits
// (FeatureBody). Features are given as their ticket.FeatureID.
//
// With merge_policy pr or auto, Watcher (the reconciler's review hook) pushes the feature's branch,
// opens a PR for it (or adopts the one already open for that head branch), enables auto-merge for
// auto when doctor's safety check passes, and then polls the PR: merged → done, closed → failed,
// and while it is open: a PR behind its base is updated once per head, required checks that fail
// even after one rerun send the feature back to its worker (in-progress), counted against
// max_attempts, and a conflict with the base or a review requesting changes sends it back as a PR
// round, counted against max_pr_rounds.
// With merge_policy local, or pr/auto in a repository with no remote, the feature waits in review
// until a person accepts it, and MergeLocal merges its branch into the default branch in the main
// checkout. The reconciler reaps done features afterwards.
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

// subject is the feature going through review, given as its ticket.FeatureID.
type subject struct {
	ID    ticket.ID
	Title string
	// CommitTitle is the conventional-commit title of the feature's PR and merge commit
	// (feature.CommitTitle).
	CommitTitle string
	Branch      string // recorded, else the one dispatch would cut
	PR          string
	Worker      string
	Attempts    int
	Feature     *feature.Feature
	// snap is the PR snapshot this pass is filling in (poll), or nil.
	snap *PRSnapshot
}

// mergeCmd is the command that accepts the subject locally.
func (s subject) mergeCmd() string { return "rotor feature merge " + s.ID.String() }

// find loads a feature and checks it is in review. A kind that delivers a report (a spike) never
// reaches review, and is refused here so no PR is opened or merged for it.
func find(cfg config.Config, id ticket.ID) (subject, error) {
	if !id.IsFeature() {
		return subject{}, fmt.Errorf("%s is a ticket: features go through review, not tickets", id)
	}
	f, err := feature.Find(cfg.Root, id.Feature)
	if err != nil {
		return subject{}, err
	}
	if p := f.Playbook(); p.Deliverable != feature.DeliverPR {
		return subject{}, fmt.Errorf("feature %s is a %s: it delivers a report, not a PR, and never goes through review", f.ID(), p.Kind)
	}
	s := subject{ID: id, Title: f.Title(), CommitTitle: feature.CommitTitle(f), Branch: or(f.Branch, dispatch.FeaturePlanFor(cfg, f).Branch),
		PR: f.PR, Worker: f.Worker, Attempts: f.Attempts, Feature: f}
	if f.Status != ticket.Review {
		return s, fmt.Errorf("feature %s is %s, not %s", f.ID(), f.Status, ticket.Review)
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

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
