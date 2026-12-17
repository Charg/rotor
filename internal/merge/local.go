package merge

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/ticket"
)

// LocalMerge is what accepting a merging job (its ticket.JobID) locally would
// do.
type LocalMerge struct {
	ID    ticket.ID
	Title string
	// CommitTitle is the merge commit's subject (job.CommitTitle).
	CommitTitle string
	Branch      string
	// Into is the default branch, checked out in the main checkout.
	Into string
	// Merged: Branch is already in Into, so accepting only marks the job done.
	Merged bool
	// FastForward: Into can fast-forward to Branch. When neither Merged nor FastForward is set the
	// branch has diverged and, unless Squash, needs a merge commit.
	FastForward bool
	// Squash: local_squash is on, so the branch lands as one new commit on Into whether or not it
	// could fast-forward, and never needs a merge commit.
	Squash bool
	// Commits counts the branch's commits Into lacks.
	Commits int
	// Push is where the landed commit is pushed with local_push, as <remote>/<branch>
	// ("origin/main"), or "".
	Push string
	// remote is Push's remote.
	remote string
	// Warning is the merge-policy fallback warning, if any.
	Warning string
}

// Prompt is the question to put to a person before MergeLocal.
func (m LocalMerge) Prompt() string {
	switch {
	case m.Merged:
		return fmt.Sprintf("%s is already in %s: mark %s done?", m.Branch, m.Into, m.ID)
	case m.Squash:
		return fmt.Sprintf("squash %s (%d commit%s) onto %s as one commit%s?", m.ID, m.Commits, plural(m.Commits), m.Into, m.pushing())
	case m.FastForward:
		return fmt.Sprintf("merge %s: fast-forward %s to %s%s?", m.ID, m.Into, m.Branch, m.pushing())
	}
	return fmt.Sprintf("%s has diverged from %s: create a merge commit for %s%s?", m.Branch, m.Into, m.ID, m.pushing())
}

// pushing is the prompt's " and push to <remote>" with local_push, else "".
func (m LocalMerge) pushing() string {
	if m.Push == "" {
		return ""
	}
	return " and push to " + m.remote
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

// BranchError refuses a local merge into a main checkout that doesn't have the default branch
// checked out: Current is the branch it has, "" for a detached HEAD.
type BranchError struct {
	Current, Into string
}

func (e *BranchError) Error() string {
	if e.Current == "" {
		return fmt.Sprintf("the main checkout has a detached HEAD: check out %s there first", e.Into)
	}
	return fmt.Sprintf("the main checkout has %s checked out, not the default branch %s: check out %s there first", e.Current, e.Into, e.Into)
}

// PushError is a local_push the remote refused for a reason other than a moved remote (a hook,
// auth, a protected branch): nothing landed. Err is git's error.
type PushError struct {
	Remote, Base string
	// Target is the commit that was refused.
	Target string
	Err    error
}

func (e *PushError) Error() string {
	return fmt.Sprintf("push to %s/%s: %v", e.Remote, e.Base, e.Err)
}

func (e *PushError) Unwrap() error { return e.Err }

// PrepareLocal checks that the merging job (its ticket.JobID) id can be accepted
// locally and says how: it must be in merging under an effective merge_policy of local, the main
// checkout must be clean and on the default branch, and its branch must exist. A job whose
// merges_after aren't all done is refused with a *WaitError.
func PrepareLocal(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID) (LocalMerge, error) {
	m, _, err := prepareLocal(ctx, git, cfg, id, false)
	return m, err
}

// prepareLocal is PrepareLocal. With sync and local_push it first brings the default branch up to
// date with the remote's (syncBase), so what it reports is what MergeLocal would land.
func prepareLocal(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID, sync bool) (LocalMerge, subject, error) {
	t, err := find(cfg, id)
	if err != nil {
		return LocalMerge{}, t, err
	}
	cfg = t.cfg // the job's repo: its policy, and its main checkout to merge into
	target, err := Resolve(ctx, git, cfg)
	if err != nil {
		return LocalMerge{}, t, err
	}
	if target.Policy != config.MergeLocal {
		pr := "its PR"
		if t.PR != "" {
			pr = t.PR
		}
		return LocalMerge{}, t, fmt.Errorf("merge_policy is %s: %s merges through %s, not locally", target.Policy, id, pr)
	}
	if len(t.waiting) > 0 {
		return LocalMerge{}, t, &WaitError{ID: id, Waiting: t.waiting}
	}
	root := cfg.Root
	m := LocalMerge{ID: id, Title: t.Title, CommitTitle: t.CommitTitle, Branch: t.Branch, Into: target.Base, Warning: target.FallbackWarning()}
	cur, err := git.CurrentBranch(ctx, root)
	if errors.Is(err, gitx.ErrDetached) {
		return m, t, &BranchError{Into: m.Into}
	}
	if err != nil {
		return m, t, err
	}
	if cur != m.Into {
		return m, t, &BranchError{Current: cur, Into: m.Into}
	}
	changes, err := git.Changes(ctx, root)
	if err != nil {
		return m, t, err
	}
	if len(changes) > 0 {
		return m, t, &DirtyError{Root: root, Changes: changes}
	}
	if ok, err := git.BranchExists(ctx, root, m.Branch); err != nil {
		return m, t, err
	} else if !ok {
		return m, t, fmt.Errorf("branch %s doesn't exist", m.Branch)
	}
	if cfg.LocalPush {
		if target.Remote == "" {
			return m, t, errors.New("local_push is on, but the repository has no remote: add one or turn off local_push")
		}
		m.Push, m.remote = target.Remote+"/"+target.Base, target.Remote
		if sync {
			if err := syncBase(ctx, git, root, target.Remote, target.Base); err != nil {
				return m, t, err
			}
		}
	}
	m.Squash = cfg.LocalSquash
	if m.Merged, err = git.IsAncestor(ctx, root, m.Branch, "HEAD"); err != nil {
		return m, t, err
	}
	if !m.Merged {
		// A landing already recorded for this branch tip, its target in HEAD: a squash (or merge
		// commit) that landed before the job could move to done.
		if l, err := landing(cfg.Data, id); err != nil {
			return m, t, err
		} else if l != nil {
			tip, err := git.Rev(ctx, root, "refs/heads/"+m.Branch)
			if err != nil {
				return m, t, err
			}
			if l.BranchTip == tip {
				if m.Merged, err = git.IsAncestor(ctx, root, l.Target, "HEAD"); err != nil {
					return m, t, err
				}
			}
		}
	}
	if m.Merged {
		return m, t, nil
	}
	if m.FastForward, err = git.IsAncestor(ctx, root, "HEAD", m.Branch); err != nil {
		return m, t, err
	}
	n, err := git.Run(ctx, root, "rev-list", "--count", "HEAD..refs/heads/"+m.Branch)
	if err != nil {
		return m, t, err
	}
	if m.Commits, err = strconv.Atoi(n); err != nil {
		return m, t, fmt.Errorf("count %s's commits: %w", m.Branch, err)
	}
	return m, t, nil
}

// syncBase fetches <remote>/<base> and fast-forwards the checked-out base to it. A base with
// commits the remote lacks is refused with a *BaseAheadError: rotor never force-pushes, so a
// person pushes or drops them first.
func syncBase(ctx context.Context, git gitx.Git, root, remote, base string) error {
	if err := git.Fetch(ctx, root, remote, base); err != nil {
		return fmt.Errorf("fetch %s/%s: %w", remote, base, err)
	}
	upstream := "refs/remotes/" + remote + "/" + base
	count := func(rng string) (int, error) {
		n, err := git.Run(ctx, root, "rev-list", "--count", rng)
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(n)
	}
	ahead, err := count(upstream + "..HEAD")
	if err != nil {
		return err
	}
	behind, err := count("HEAD.." + upstream)
	if err != nil {
		return err
	}
	if ahead > 0 {
		return &BaseAheadError{Base: base, Upstream: remote + "/" + base, Ahead: ahead, Behind: behind}
	}
	if behind > 0 {
		if _, err := git.Run(ctx, root, "merge", "--ff-only", "--quiet", upstream); err != nil {
			return fmt.Errorf("fast-forward %s to %s/%s: %w", base, remote, base, err)
		}
	}
	return nil
}

// BaseAheadError refuses a local accept with local_push while the default branch has commits its
// remote lacks: pushing the landed commit would push them too, and rotor never force-pushes.
type BaseAheadError struct {
	Base, Upstream string
	// Ahead counts the local commits Upstream lacks, Behind Upstream's commits Base lacks.
	Ahead, Behind int
}

func (e *BaseAheadError) Error() string {
	if e.Behind > 0 {
		return fmt.Sprintf("%s has diverged from %s (%d local commit%s, %d on the remote): reconcile them by hand, then accept again; rotor never force-pushes",
			e.Base, e.Upstream, e.Ahead, plural(e.Ahead), e.Behind)
	}
	return fmt.Sprintf("%s has %d commit%s %s lacks: push or drop them first, then accept again; rotor pushes only the job's commit",
		e.Base, e.Ahead, plural(e.Ahead), e.Upstream)
}

// RemoteMovedError is a local_push the remote refused because its default branch moved after
// rotor fetched it. Nothing landed: accepting again builds on the new tip.
type RemoteMovedError struct {
	Remote, Base string
}

func (e *RemoteMovedError) Error() string {
	return fmt.Sprintf("%s/%s moved: run it again", e.Remote, e.Base)
}

// landing is the merge record's landing of job id, or nil.
func landing(data string, id ticket.ID) (*Landing, error) {
	rec, err := loadRecord[MergeRecord](MergeRecordPath(data, id))
	return rec.Landing, err
}

// LocalResult is what MergeLocal did.
type LocalResult struct {
	LocalMerge
	// Commit is the default branch's new tip.
	Commit string
	// Event is the merging → done transition.
	Event events.Event
}

func (r LocalResult) String() string {
	pushed := ""
	if r.Push != "" && !r.Merged {
		pushed = ", pushed to " + r.remote
	}
	if r.Squash && !r.Merged {
		return fmt.Sprintf("%s → done: squashed %s onto %s%s", r.ID, short(r.Commit), r.Into, pushed)
	}
	how := "fast-forwarded"
	switch {
	case r.Merged:
		how = "already had"
	case !r.FastForward:
		how = "merge commit " + short(r.Commit) + " on"
	}
	return fmt.Sprintf("%s → done: %s %s %s%s", r.ID, how, r.Into, r.Branch, pushed)
}

// MergeLocal accepts the merging job (its ticket.JobID) id: it lands the job's branch on the
// default branch in the main checkout and moves the job to done (the reconciler then reaps it).
//
// It first works out the commit the default branch should end at, its target, without touching
// the main checkout: with local_squash one new commit on HEAD holding the branch's changes
// (CommitTitle, a blank line, the PR body and a Rotor-Job trailer); otherwise the branch tip when
// HEAD can fast-forward to it, or, when the branch has diverged and mergeCommit is set (the person
// confirmed it), a merge commit of the two; unconfirmed, it refuses with a *DivergedError. A merge
// that conflicts returns an error naming the files and changes nothing.
//
// With local_push it first fetches the remote's default branch and fast-forwards the checkout to
// it (refusing a default branch with commits the remote lacks, *BaseAheadError), and pushes the
// target to it, never forced, before the checkout moves: a remote that moved in between is a
// *RemoteMovedError, any other refusal is a *PushError carrying git's error, and nothing has
// landed in either case. A checkout off the default branch is refused with a *BranchError, one
// with uncommitted changes with a *DirtyError.
//
// The target is saved in the job's merge record (Landing) before it is pushed or the checkout
// fast-forwards to it, so a rerun after a crash lands nothing twice: a target already in HEAD
// (after the fetch, so one already pushed too) only finishes the transition, and a branch whose
// tip moved since gets a new target.
func MergeLocal(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID, mergeCommit bool) (LocalResult, error) {
	return mergeLocal(ctx, git, cfg, id, mergeCommit, nil)
}

// pushGate is asked, once the landing is built and recorded, before it is pushed or the main
// checkout moves to it. An error stops the accept there: nothing pushed, nothing moved. The merge
// watcher's auto-accept gates its pushes with it (prePush); a person's accept has none.
type pushGate func(ctx context.Context, t subject, m LocalMerge, l Landing) error

// mergeLocal is MergeLocal, asking gate (when not nil) before the push.
func mergeLocal(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID, mergeCommit bool, gate pushGate) (LocalResult, error) {
	m, t, err := prepareLocal(ctx, git, cfg, id, true)
	if err != nil {
		return LocalResult{}, err
	}
	root, data := t.cfg.Root, t.cfg.Data
	res := LocalResult{LocalMerge: m}
	var detail string
	if m.Merged {
		detail = fmt.Sprintf("local merge: %s already in %s", m.Branch, m.Into)
	} else {
		l, err := buildLanding(ctx, git, t, m, mergeCommit)
		if ce, ok := errors.AsType[*LocalConflictError](err); ok {
			return res, errors.Join(err, recordConflict(t, ce))
		}
		if err != nil {
			return res, err
		}
		if gate != nil {
			if err := gate(ctx, t, m, l); err != nil {
				return res, err
			}
		}
		if m.Push != "" {
			err := git.PushCommit(ctx, root, m.remote, l.Target, m.Into)
			if _, ok := errors.AsType[*gitx.PushRejectedError](err); ok {
				return res, &RemoteMovedError{Remote: m.remote, Base: m.Into}
			}
			if err != nil {
				return res, &PushError{Remote: m.remote, Base: m.Into, Target: l.Target, Err: err}
			}
		}
		if _, err := git.Run(ctx, root, "merge", "--ff-only", "--quiet", l.Target); err != nil {
			return res, err
		}
		switch {
		case m.Squash:
			detail = fmt.Sprintf("local merge: squashed %s onto %s", m.Branch, m.Into)
		case m.FastForward:
			detail = fmt.Sprintf("local merge: fast-forwarded %s to %s", m.Into, m.Branch)
		default:
			detail = fmt.Sprintf("local merge: merge commit of %s into %s", m.Branch, m.Into)
		}
	}
	if res.Commit, err = git.Run(ctx, root, "rev-parse", "HEAD"); err != nil {
		return res, err
	}
	if !m.Merged {
		detail += " (" + short(res.Commit) + ")"
		if m.Push != "" {
			detail += ", pushed to " + m.Push
		}
	}
	res.Event, err = t.move(data, ticket.Done, detail, change{})
	return res, err
}

// buildLanding works out the commit t's branch lands as on HEAD (see MergeLocal) and saves it in
// t's merge record, only when the record changes. A landing recorded for the same branch tip on
// the same HEAD is reused.
func buildLanding(ctx context.Context, git gitx.Git, t subject, m LocalMerge, mergeCommit bool) (Landing, error) {
	root, data := t.cfg.Root, t.cfg.Data
	path := MergeRecordPath(data, t.ID)
	rec, err := loadRecord[MergeRecord](path)
	if err != nil {
		return Landing{}, err
	}
	head, err := git.Rev(ctx, root, "HEAD")
	if err != nil {
		return Landing{}, err
	}
	tip, err := git.Rev(ctx, root, "refs/heads/"+m.Branch)
	if err != nil {
		return Landing{}, err
	}
	if l := rec.Landing; l != nil && l.BranchTip == tip && l.BaseBefore == head {
		return *l, nil
	}
	l := Landing{BranchTip: tip, BaseBefore: head}
	switch {
	case m.Squash:
		body, err := jobBody(ctx, git, data, root, t)
		if err != nil {
			return l, err
		}
		msg := fmt.Sprintf("%s\n\n%s\n\nRotor-Job: %s\n", m.CommitTitle, strings.TrimSpace(body), m.ID)
		if l.Target, err = commitMerge(ctx, git, root, m, head, tip, []string{head}, msg); err != nil {
			return l, err
		}
	case m.FastForward:
		l.Target = tip
	case !mergeCommit:
		return l, &DivergedError{Branch: m.Branch, Into: m.Into}
	default:
		msg := fmt.Sprintf("%s\n\nMerge %s, rotor job %s\n", m.CommitTitle, m.Branch, m.ID)
		if l.Target, err = commitMerge(ctx, git, root, m, head, tip, []string{head, tip}, msg); err != nil {
			return l, err
		}
	}
	rec.Landing = &l
	return l, saveRecord(path, rec)
}

// recordConflict keeps conflict c of t in its merge record and logs it, once per branch tip, base
// tip and stay in merging, for the merge watcher to send the job back to its worker
// (localConflict).
func recordConflict(t subject, c *LocalConflictError) error {
	data := t.cfg.Data
	round, err := mergingRound(data, t.ID)
	if err != nil {
		return err
	}
	path := MergeRecordPath(data, t.ID)
	rec, err := loadRecord[MergeRecord](path)
	if err != nil {
		return err
	}
	lc := LocalConflict{Files: c.Files, BranchTip: c.BranchTip, BaseTip: c.BaseTip, Round: round}
	if old := rec.LocalConflict; old != nil && old.BranchTip == lc.BranchTip && old.BaseTip == lc.BaseTip && old.Round == lc.Round {
		return nil
	}
	rec.LocalConflict = &lc
	if err := saveRecord(path, rec); err != nil {
		return err
	}
	return events.Append(data, events.Event{Ticket: t.ID.String(), Actor: string(ticket.Rotor),
		Detail: fmt.Sprintf("local merge: %s; it goes back to its worker", c.Error())})
}

// commitMerge creates the commit of merging tip into head with parents and msg, touching no
// checkout. A conflict returns a *LocalConflictError.
func commitMerge(ctx context.Context, git gitx.Git, root string, m LocalMerge, head, tip string, parents []string, msg string) (string, error) {
	tree, err := git.MergeTree(ctx, root, head, tip)
	if ce, ok := errors.AsType[*gitx.ConflictError](err); ok {
		return "", &LocalConflictError{Branch: m.Branch, Into: m.Into, Files: ce.Files, BranchTip: tip, BaseTip: head}
	}
	if err != nil {
		return "", err
	}
	return git.CommitTree(ctx, root, tree, parents, msg)
}

// LocalConflictError refuses a local merge whose branch conflicts with the default branch. Nothing
// changed; MergeLocal records it, and the merge watcher sends the job back to its worker.
type LocalConflictError struct {
	Branch, Into string
	Files        []string
	// BranchTip and BaseTip are the commits that conflict.
	BranchTip, BaseTip string
}

func (e *LocalConflictError) Error() string {
	return fmt.Sprintf("%s conflicts with %s on %s: nothing was merged", e.Branch, e.Into, strings.Join(e.Files, ", "))
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
