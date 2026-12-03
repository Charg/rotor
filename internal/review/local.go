package review

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/ticket"
)

// LocalMerge is what accepting a review ticket, or a feature (its ticket.FeatureID), locally would
// do.
type LocalMerge struct {
	ID     ticket.ID
	Title  string
	Branch string
	// Into is the default branch, checked out in the main checkout.
	Into string
	// Merged: Branch is already in Into, so accepting only marks the ticket done.
	Merged bool
	// FastForward: Into can fast-forward to Branch. When neither Merged nor FastForward is set the
	// branch has diverged and needs a merge commit.
	FastForward bool
	// Warning is the merge-policy fallback warning, if any.
	Warning string
}

// Prompt is the question to put to a person before MergeLocal.
func (m LocalMerge) Prompt() string {
	switch {
	case m.Merged:
		return fmt.Sprintf("%s is already in %s: mark %s done?", m.Branch, m.Into, m.ID)
	case m.FastForward:
		return fmt.Sprintf("merge %s: fast-forward %s to %s?", m.ID, m.Into, m.Branch)
	}
	return fmt.Sprintf("%s has diverged from %s: create a merge commit for %s?", m.Branch, m.Into, m.ID)
}

// DivergedError refuses a local merge that needs a merge commit nobody confirmed.
type DivergedError struct {
	Branch, Into string
}

func (e *DivergedError) Error() string {
	return fmt.Sprintf("%s has diverged from %s: it can't fast-forward, and a merge commit needs confirming", e.Branch, e.Into)
}

// DirtyError refuses a local merge into a main checkout with uncommitted changes.
type DirtyError struct {
	Root    string
	Changes []string
}

func (e *DirtyError) Error() string {
	n := len(e.Changes)
	s := fmt.Sprintf("the main checkout has uncommitted changes (%d file%s", n, map[bool]string{true: "", false: "s"}[n == 1])
	if n > 0 {
		s += ": " + strings.TrimSpace(e.Changes[0])
		if n > 1 {
			s += ", …"
		}
	}
	return s + "): commit or stash them, then merge again"
}

// PrepareLocal checks that the review ticket id (or feature, for a ticket.FeatureID) can be accepted locally and says how: it must be in
// review under an effective merge_policy of local, the main checkout must be clean and on the
// default branch, and the ticket's branch must exist.
func PrepareLocal(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID) (LocalMerge, error) {
	root := cfg.Root
	s, err := findSubject(cfg, id)
	if err != nil {
		return LocalMerge{}, err
	}
	target, err := Resolve(ctx, git, cfg)
	if err != nil {
		return LocalMerge{}, err
	}
	if target.Policy != config.MergeLocal {
		pr := "its PR"
		if s.pr != "" {
			pr = s.pr
		}
		return LocalMerge{}, fmt.Errorf("merge_policy is %s: %s merges through %s, not locally", target.Policy, id, pr)
	}
	m := LocalMerge{ID: id, Title: s.title, Branch: s.branch, Into: target.Base, Warning: target.FallbackWarning()}
	cur, err := git.CurrentBranch(ctx, root)
	if errors.Is(err, gitx.ErrDetached) {
		return m, fmt.Errorf("the main checkout has a detached HEAD: check out %s there first", m.Into)
	}
	if err != nil {
		return m, err
	}
	if cur != m.Into {
		return m, fmt.Errorf("the main checkout has %s checked out, not the default branch %s: check out %s there first", cur, m.Into, m.Into)
	}
	changes, err := git.Changes(ctx, root)
	if err != nil {
		return m, err
	}
	if len(changes) > 0 {
		return m, &DirtyError{Root: root, Changes: changes}
	}
	if ok, err := git.BranchExists(ctx, root, m.Branch); err != nil {
		return m, err
	} else if !ok {
		return m, fmt.Errorf("branch %s doesn't exist", m.Branch)
	}
	if m.Merged, err = git.IsAncestor(ctx, root, m.Branch, "HEAD"); err != nil {
		return m, err
	}
	if !m.Merged {
		if m.FastForward, err = git.IsAncestor(ctx, root, "HEAD", m.Branch); err != nil {
			return m, err
		}
	}
	return m, nil
}

// LocalResult is what MergeLocal did.
type LocalResult struct {
	LocalMerge
	// Commit is the default branch's new tip.
	Commit string
	// Event is the review → done transition.
	Event events.Event
}

func (r LocalResult) String() string {
	how := "fast-forwarded"
	switch {
	case r.Merged:
		how = "already had"
	case !r.FastForward:
		how = "merge commit " + short(r.Commit) + " on"
	}
	return fmt.Sprintf("%s → done: %s %s %s", r.ID, how, r.Into, r.Branch)
}

// MergeLocal accepts the review ticket id: it merges the ticket's branch into the default branch in
// the main checkout and moves the ticket to done (the reconciler then reaps it). It fast-forwards
// when it can; when the branch has diverged it creates a merge commit only if mergeCommit is set
// (the person confirmed it), and otherwise refuses with a DivergedError. A merge that conflicts is
// aborted, leaving the main checkout as it was. Run again after a crash, it finds the branch
// already merged and only finishes the transition.
func MergeLocal(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID, mergeCommit bool) (LocalResult, error) {
	m, err := PrepareLocal(ctx, git, cfg, id)
	if err != nil {
		return LocalResult{}, err
	}
	root := cfg.Root
	res := LocalResult{LocalMerge: m}
	var detail string
	switch {
	case m.Merged:
		detail = fmt.Sprintf("local merge: %s already in %s", m.Branch, m.Into)
	case m.FastForward:
		if _, err := git.Run(ctx, root, "merge", "--ff-only", "--quiet", m.Branch); err != nil {
			return res, err
		}
		detail = fmt.Sprintf("local merge: fast-forwarded %s to %s", m.Into, m.Branch)
	case !mergeCommit:
		return res, &DivergedError{Branch: m.Branch, Into: m.Into}
	default:
		kind := "ticket"
		if id.IsFeature() {
			kind = "feature"
		}
		msg := fmt.Sprintf("Merge %s: %s\n\nrotor %s %s", m.Branch, m.Title, kind, m.ID)
		if _, err := git.Run(ctx, root, "merge", "--no-ff", "--no-edit", "--quiet", "-m", msg, m.Branch); err != nil {
			_, abortErr := git.Run(ctx, root, "merge", "--abort")
			return res, errors.Join(fmt.Errorf("merge %s into %s failed, merge aborted: resolve it by hand: %w", m.Branch, m.Into, err), abortErr)
		}
		detail = fmt.Sprintf("local merge: merge commit of %s into %s", m.Branch, m.Into)
	}
	if res.Commit, err = git.Run(ctx, root, "rev-parse", "HEAD"); err != nil {
		return res, err
	}
	if !m.Merged {
		detail += " (" + short(res.Commit) + ")"
	}
	if id.IsFeature() {
		_, res.Event, err = feature.Transition(root, feature.Request{
			Serial: id.Feature, From: ticket.Review, To: ticket.Done, Actor: ticket.Rotor, Detail: detail,
		})
		return res, err
	}
	_, res.Event, err = ticket.Transition(root, ticket.Request{
		ID: id, From: ticket.Review, To: ticket.Done, Actor: ticket.Rotor, Detail: detail,
	})
	return res, err
}

// subject is what a local merge needs to know of the ticket or feature it accepts.
type subject struct{ title, branch, pr string }

// findSubject loads the review ticket id, or for a ticket.FeatureID the review feature.
func findSubject(cfg config.Config, id ticket.ID) (subject, error) {
	if !id.IsFeature() {
		t, err := find(cfg.Root, id)
		if err != nil {
			return subject{}, err
		}
		return subject{t.Title, branch(cfg, t), t.PR}, nil
	}
	f, err := feature.Find(cfg.Root, id.Feature)
	if err != nil {
		return subject{}, err
	}
	if f.Status != ticket.Review {
		return subject{}, fmt.Errorf("feature %s is %s, not %s", f.ID(), f.Status, ticket.Review)
	}
	b := f.Branch
	if b == "" {
		b = dispatch.FeaturePlanFor(cfg, f).Branch
	}
	return subject{f.Title(), b, f.PR}, nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
