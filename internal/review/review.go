// Package review takes a satisfied ticket from review to done according to merge_policy.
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

// branch is the ticket's branch: the one recorded, else the one dispatch would cut.
func branch(cfg config.Config, t *ticket.Ticket) string {
	if t.Branch != "" {
		return t.Branch
	}
	return dispatch.PlanFor(cfg, t).Branch
}

// find loads a ticket and checks it is in review.
func find(root string, id ticket.ID) (*ticket.Ticket, error) {
	t, err := ticket.Find(root, id)
	if err != nil {
		return nil, err
	}
	if t.Status != ticket.Review {
		return nil, fmt.Errorf("ticket %s is %s, not %s", id, t.Status, ticket.Review)
	}
	return t, nil
}
