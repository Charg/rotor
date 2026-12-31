package merge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// PR states as gh reports them.
const (
	StateOpen   = "OPEN"
	StateClosed = "CLOSED"
	StateMerged = "MERGED"
)

// AwaitingLocal starts the event-log notice that a merging job waits for a person to accept it.
const AwaitingLocal = "awaiting local merge"

// Watcher is the reconciler's merge hook (reconcile.MergeWatcher).
type Watcher struct {
	// Config is the project's config. Each job merges through its own repo: WatchMerge works with
	// that repo's config (forJob).
	Config config.Config
	Git    gitx.Git
	GH     GH
	// Core reaches the worker when the PR's checks fail. Nil means no core: the message waits for
	// the next worker.
	Core hc.API
	// Verifier runs an auto-accept's pre-push verify (local_accept auto, when the base moved since
	// grading). Nil means none: such a push fails until there is one.
	Verifier Verifier
	// Now is the clock for stall timing (default time.Now).
	Now func() time.Time
}

// WatchMerge takes the next review step for a merging job and describes it for the event log
// ("" when nothing changed, or the step was a transition or job update, which log themselves).
//
//   - local (configured, or pr/auto with no remote): once per stay in merging, a notice that the
//     job waits for a person to accept it (board key m, `rotor job merge`); when an accept in
//     this stay found the branch conflicting with the default branch, the job goes back to its
//     worker instead (localConflict, a PR round like a PR's conflict). Under local_accept auto it
//     lands the job itself instead of the notice (autoLand); a person's accept still works.
//   - pr/auto, no PR recorded yet: push the branch, adopt the PR open for it or open one, enable
//     auto-merge for auto when the default branch passes doctor's safety check, and record the PR.
//   - pr/auto, once the PR is recorded again after a review PR round: post the worker's replies
//     to the review and ask the reviewers who requested changes to review again (postReplies).
//   - with merges_after not all done (subject.waiting), the job is held: no auto-merge, failing
//     checks neither rerun nor sent back, no stall, no local-merge notice; conflicts and reviews
//     still send it back. The wait's start and end are logged once each (trackWait).
//   - pr/auto with a PR: merged → done, closed without merging → failed, open → watchOpen: a
//     conflict with the base sends the job back to its worker (a PR round, capped by
//     max_pr_rounds), a branch behind its base (BEHIND, or the compare API's behind_by) is updated once per head and
//     base tip, and failing required checks
//     are rerun once per head commit, a second failure sending the job back to in-progress with
//     the failing checks and their log tail for the worker (see checkPR).
func (w *Watcher) WatchMerge(ctx context.Context, id ticket.ID) (string, error) {
	t, err := find(w.Config, id)
	if err != nil {
		return "", err
	}
	w = w.forJob(t)
	target, err := Resolve(ctx, w.Git, w.Config)
	if err != nil {
		return "", err
	}
	wait, err := w.trackWait(ctx, t, target)
	if err != nil {
		return "", err
	}
	switch {
	case target.Policy == config.MergeLocal:
		if bounced, err := w.localConflict(ctx, t, target); bounced || err != nil {
			return wait, err
		}
		if len(t.waiting) > 0 {
			return wait, nil
		}
		// The accept notice, and an auto-accept, wait for the preview at the head ([preview]).
		if ready, _, err := w.previewGate(ctx, t); !ready || err != nil {
			return wait, err
		}
		if w.Config.AutoAccept() {
			detail, err := w.autoLand(ctx, t, target)
			return joinDetails(wait, detail), err
		}
		note, err := w.notifyLocal(t, target)
		return joinDetails(wait, note), err
	case t.PR == "":
		// The PR, and with it auto-merge, waits for the preview at the head ([preview]).
		if ready, _, err := w.previewGate(ctx, t); !ready || err != nil {
			return wait, err
		}
		url, err := w.open(ctx, t, target)
		if err != nil {
			return "", err
		}
		t.PR = url
		return joinDetails(wait, w.postNote(ctx, t)), nil
	}
	note := w.postNote(ctx, t)
	detail, err := w.poll(ctx, t, target)
	return joinDetails(wait, note, detail), err
}

// joinDetails joins the non-empty details with "; ".
func joinDetails(details ...string) string {
	return strings.Join(slices.DeleteFunc(details, func(s string) bool { return s == "" }), "; ")
}

// forJob returns a copy of w working in subject t's repo.
func (w *Watcher) forJob(t subject) *Watcher {
	c := *w
	c.Config = t.cfg
	return &c
}

// localConflict sends t back to its worker when a local accept in this stay in merging found its
// branch, at its current tip, conflicting with the default branch (MergeRecord.LocalConflict): a
// PR round for a conflict (prBounce), with feedback naming the files.
func (w *Watcher) localConflict(ctx context.Context, t subject, target Target) (bool, error) {
	rec, err := loadRecord[MergeRecord](MergeRecordPath(w.data(), t.ID))
	if err != nil || rec.LocalConflict == nil {
		return false, err
	}
	c := *rec.LocalConflict
	round, err := mergingRound(w.data(), t.ID)
	if err != nil || c.Round != round {
		return false, err
	}
	if tip, err := w.Git.Rev(ctx, w.Config.Root, "refs/heads/"+t.Branch); err != nil || tip != c.BranchTip {
		return false, err
	}
	if err := w.stopRecordedVerify(ctx, t); err != nil {
		return false, err
	}
	files := strings.Join(c.Files, ", ")
	what := fmt.Sprintf("merging %s into %s conflicts on %s", t.Branch, target.Base, files)
	return true, w.prBounce(ctx, t, target, reasonConflict, StatusConflicts, what, nil, func(n, limit int) string {
		return grade.JobConflictFeedback(grade.PRConflict{
			Base: target.Base, Branch: t.Branch, Files: files, Verify: w.Config.Verify, Round: n, Limit: limit,
		})
	})
}

// notifyLocal returns the awaiting-local-merge notice unless it was logged since t went to merging.
func (w *Watcher) notifyLocal(t subject, target Target) (string, error) {
	evs, err := events.Read(w.Config.Data)
	if err != nil {
		return "", err
	}
	id := t.ID.String()
	for _, e := range slices.Backward(evs) {
		if e.Ticket != id {
			continue
		}
		if strings.Contains(e.Detail, AwaitingLocal) {
			return "", nil
		}
		if e.To == string(ticket.Merging) && e.From != string(ticket.Merging) {
			break
		}
	}
	msg := fmt.Sprintf("%s of %s into %s: press m on the board or run `%s`", AwaitingLocal, t.Branch, target.Base, t.mergeCmd())
	if warn := target.FallbackWarning(); warn != "" {
		msg += " (" + warn + ")"
	}
	return msg, nil
}

// pr is one entry of `gh pr list --json url,state,headRefOid`, or what viewPR reads with
// `gh pr view --json prViewFields`, which adds its base, mergeability, review decision and
// auto-merge.
type pr struct {
	URL              string `json:"url"`
	State            string `json:"state"`
	HeadRefOid       string `json:"headRefOid"`
	Mergeable        string `json:"mergeable"`
	MergeStateStatus string `json:"mergeStateStatus"`
	ReviewDecision   string `json:"reviewDecision"`
	BaseRefName      string `json:"baseRefName"`
	// AutoMergeRequest is null unless auto-merge is enabled.
	AutoMergeRequest json.RawMessage `json:"autoMergeRequest"`
}

// prViewFields are what viewPR reads with `gh pr view --json`.
const prViewFields = "state,headRefOid,baseRefName,mergeable,mergeStateStatus,reviewDecision,autoMergeRequest"

// open pushes t's branch, finds or opens its PR, enables auto-merge for auto and records the PR in
// the job, and returns the PR's URL. Every step is safe to repeat: until the PR is recorded, the next pass does
// it again and adopts the PR it opened.
func (w *Watcher) open(ctx context.Context, t subject, target Target) (string, error) {
	data := w.data()
	root := w.Config.Root
	b := t.Branch
	if _, err := w.Git.Run(ctx, root, "push", "--quiet", target.Remote, "refs/heads/"+b+":refs/heads/"+b); err != nil {
		return "", fmt.Errorf("push %s: %w", b, err)
	}
	tip, err := w.Git.Run(ctx, root, "rev-parse", "refs/heads/"+b)
	if err != nil {
		return "", err
	}
	url, state, err := w.find(ctx, b, tip)
	if err != nil {
		return "", err
	}
	detail := "PR " + url + " adopted"
	if url == "" {
		body, err := w.body(ctx, t)
		if err != nil {
			return "", err
		}
		out, err := w.GH.Run(ctx, root, "pr", "create", "--head", b, "--base", target.Base, "--title", t.CommitTitle, "--body", body)
		if err != nil {
			return "", fmt.Errorf("open a PR for %s: %w", b, err)
		}
		if url = lastURL(out); url == "" {
			return "", fmt.Errorf("gh pr create printed no PR URL: %q", strings.TrimSpace(string(out)))
		}
		state, detail = StateOpen, "PR "+url+" opened"
	}
	switch {
	case target.Policy != config.MergeAuto || state != StateOpen:
	case len(t.waiting) > 0:
		detail += "; auto-merge waits for " + WaitingText(t.waiting)
	default:
		detail += "; " + w.enableAuto(ctx, url, target.Base, t.CommitTitle)
	}
	if _, err := t.move(data, ticket.Merging, "merge: "+detail, change{PR: &url}); err != nil {
		return "", err
	}
	// A new or re-adopted PR replaces the snapshot of the one before (bounced, say).
	_, err = SavePRSnapshot(data, t.ID, PRSnapshot{URL: url, State: state, Base: target.Base}, w.now())
	return url, err
}

// find returns the PR to adopt for head branch b: the open one, else one merged at tip (opened and
// merged before rotor recorded it). Closed PRs, and PRs merged from an earlier attempt, are left
// alone. url is "" when there is none.
func (w *Watcher) find(ctx context.Context, b, tip string) (url, state string, err error) {
	out, err := w.GH.Run(ctx, w.Config.Root, "pr", "list", "--head", b, "--state", "all", "--json", "url,state,headRefOid")
	if err != nil {
		return "", "", fmt.Errorf("look for a PR from %s: %w", b, err)
	}
	var prs []pr
	if err := json.Unmarshal(out, &prs); err != nil {
		return "", "", fmt.Errorf("gh pr list: %w", err)
	}
	for _, p := range prs {
		if p.State == StateOpen {
			return p.URL, p.State, nil
		}
	}
	for _, p := range prs {
		if p.State == StateMerged && p.HeadRefOid == tip {
			return p.URL, p.State, nil
		}
	}
	return "", "", nil
}

// enableAuto turns on squash auto-merge for the PR at url if base passes doctor's safety check, and
// says what it did. A refusal or failure leaves the PR for a person to merge; it is not an error.
// The squash commit's subject is title and the PR number, whatever the repository's default (an
// adopted PR keeps its own title, but its merge commit is still conventional).
func (w *Watcher) enableAuto(ctx context.Context, url, base, title string) string {
	if _, err := doctor.AutoMergeSafe(ctx, w.GH, w.Config.Root, base); err != nil {
		return "auto-merge not enabled (" + err.Error() + "): merge it by hand"
	}
	if _, err := w.GH.Run(ctx, w.Config.Root, "pr", "merge", url, "--auto", "--squash", "--subject", squashSubject(title, url)); err != nil {
		return "auto-merge not enabled (" + firstLine(err.Error()) + "): merge it by hand"
	}
	return "auto-merge enabled"
}

// squashSubject is a squash merge commit's subject: title and, as GitHub's own default puts it,
// the number of the PR at url.
func squashSubject(title, url string) string {
	n := url[strings.LastIndex(url, "/")+1:]
	if n == "" {
		return title
	}
	return title + " (#" + n + ")"
}

// poll moves t on when its PR is merged or closed, and watches it while it is open (watchOpen). It
// records what it read in the PR's snapshot (PRSnapshot): before moving the job when the PR
// is merged or closed, after watching it while it is open, and marked bounced by a bounce.
func (w *Watcher) poll(ctx context.Context, t subject, target Target) (string, error) {
	p, err := w.viewPR(ctx, t.PR)
	if err != nil {
		return "", err
	}
	snap, err := w.snapshot(t, p)
	if err != nil {
		return "", err
	}
	t.snap = &snap
	switch p.State {
	case StateMerged:
		if err := w.saveSnapshot(t); err != nil {
			return "", err
		}
		_, err := t.move(w.Config.Data, ticket.Done, "PR merged: "+t.PR, change{})
		return "", err
	case StateClosed:
		if err := w.saveSnapshot(t); err != nil {
			return "", err
		}
		_, err := t.move(w.Config.Data, ticket.Failed, "PR closed without merging: "+t.PR, change{})
		return "", err
	case StateOpen:
		detail, err := w.watchOpen(ctx, t, target, p)
		if err != nil || snap.Bounced != "" {
			return detail, err
		}
		return detail, w.saveSnapshot(t)
	}
	return "", fmt.Errorf("PR %s: unknown state %q", t.PR, p.State)
}

// viewPR reads the PR at url (prViewFields).
func (w *Watcher) viewPR(ctx context.Context, url string) (pr, error) {
	var p pr
	out, err := w.GH.Run(ctx, w.Config.Root, "pr", "view", url, "--json", prViewFields)
	if err != nil {
		return p, fmt.Errorf("check PR %s: %w", url, err)
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return p, fmt.Errorf("gh pr view: %w", err)
	}
	return p, nil
}

// snapshot starts t's PR snapshot from what gh pr view reported. The checks are only read while the
// PR is open and mergeable, so it keeps the last ones read at the same head until checkPR reads them
// again.
func (w *Watcher) snapshot(t subject, p pr) (PRSnapshot, error) {
	s := PRSnapshot{
		URL: t.PR, State: p.State, Head: p.HeadRefOid, Base: p.BaseRefName, Mergeable: p.Mergeable,
		MergeState: p.MergeStateStatus, ReviewDecision: p.ReviewDecision,
		AutoMerge: len(p.AutoMergeRequest) > 0 && string(p.AutoMergeRequest) != "null",
	}
	old, ok, err := LoadPRSnapshot(w.Config.Data, t.ID)
	if err != nil {
		return s, err
	}
	if ok && old.URL == s.URL && old.Head == s.Head && old.Bounced == "" {
		s.Checks = old.Checks
	}
	return s, nil
}

// saveSnapshot saves t's snapshot, noting whether a rerun of its head's failed checks is in flight
// and how many reruns of its cancelled checks rotor has started while it still reruns them.
func (w *Watcher) saveSnapshot(t subject) error {
	rec, err := loadChecksRecord(w.Config.Data, t.ID)
	if err != nil {
		return err
	}
	t.snap.Rerun = rec.Rerun && rec.Head == t.snap.Head
	t.snap.CancelledReruns = 0
	if rec.Head == t.snap.Head && !rec.GaveUp {
		t.snap.CancelledReruns = rec.Cancelled
	}
	_, err = SavePRSnapshot(w.Config.Data, t.ID, *t.snap, w.now())
	return err
}

// markBounced records in t's snapshot that its PR sent it back to the worker, and why (a Status
// label). The board shows it on the in-progress card until the next submit.
func (w *Watcher) markBounced(t subject, why string) error {
	if t.snap == nil {
		return nil
	}
	t.snap.Bounced = why
	return w.saveSnapshot(t)
}

// body is t's PR body (JobBody).
func (w *Watcher) body(ctx context.Context, t subject) (string, error) {
	return jobBody(ctx, w.Git, w.data(), w.Config.Root, t)
}

// jobBody is t's PR body (JobBody), from the result notes and review report in the data directory
// data and the branch's commits in the main checkout root: a PR's body and a local squash's
// message alike.
func jobBody(ctx context.Context, git gitx.Git, data, root string, t subject) (string, error) {
	result, err := os.ReadFile(job.ResultPath(data, t.ID.Job))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	commits := map[int][]string{}
	for _, tk := range t.Job.Tickets {
		shas, err := job.TicketCommits(ctx, git, root, t.Branch, tk.ID)
		if err != nil {
			return "", fmt.Errorf("find %s's commits: %w", tk.ID, err)
		}
		commits[tk.ID.Number] = shas
	}
	rep, ok, err := review.LoadReport(data, t.ID.Job)
	if err != nil {
		return "", err
	}
	if !ok || rep.Verdict != review.Approved {
		rep = review.Report{}
	}
	return JobBody(string(result), t.Job, commits, rep), nil
}

// JobBody is a job's PR body: the worker's result notes, then a line naming the job and
// a list of its tickets, each with its commits (newest first, as commits gives them by ticket
// number), then its tracker refs (TrackerSection), then the code review's notes from rep, its
// approving report (ReviewNotes).
func JobBody(result string, f *job.Job, commits map[int][]string, rep review.Report) string {
	result = strings.TrimSpace(result)
	if result == "" {
		result = "(the worker left no result notes)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n---\nrotor job %s: %s\n\nTickets:\n", result, f.ID(), f.Title())
	for _, t := range f.Tickets {
		fmt.Fprintf(&b, "- %s: %s", t.ID, t.Title)
		shas := commits[t.ID.Number]
		if len(shas) == 0 {
			b.WriteString(" (no commit)")
		}
		for i, sha := range shas {
			sep := ", "
			if i == 0 {
				sep = " - "
			}
			b.WriteString(sep + sha)
		}
		b.WriteString("\n")
	}
	if tracker := TrackerSection(f); tracker != "" {
		b.WriteString("\n" + tracker)
	}
	if notes := ReviewNotes(rep); notes != "" {
		b.WriteString("\n" + notes)
	}
	return b.String()
}

// TrackerSection is the PR body's "## Tracker" section: a line "Fixes <ref>" per closes entry of
// f, so the tracker closes the issue when the PR merges, then "Refs <ref>" per refs entry, each
// ref as the spec writes it. It is "" when f has neither.
func TrackerSection(f *job.Job) string {
	refs := f.TrackerRefs()
	if len(refs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Tracker\n\n")
	for _, r := range refs {
		verb := "Refs"
		if r.Field == job.FieldCloses {
			verb = "Fixes"
		}
		fmt.Fprintf(&b, "%s %s\n", verb, r.Ref)
	}
	return b.String()
}

// ReviewNotes is the PR body's "## Review notes" section for code review's report rep: when a
// person waived review (rep.Waived, rotor job waive), a line with their reason and one per blocking
// finding they waived; then a line per advisory finding (reviewer, title, file:line) and per
// failed reviewer. It is "" when there is nothing to say.
func ReviewNotes(rep review.Report) string {
	advisory, failed := rep.With(review.Advisory), rep.FailedReviewers()
	if rep.Waived == nil && len(advisory) == 0 && len(failed) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Review notes\n\n")
	finding := func(prefix string, f review.Finding) {
		b.WriteString("- " + prefix)
		if f.Reviewer != "" {
			b.WriteString(f.Reviewer + ": ")
		}
		b.WriteString(f.Title)
		if w := f.Where(); w != "" {
			b.WriteString(" (" + w + ")")
		}
		b.WriteString("\n")
	}
	if rep.Waived != nil {
		fmt.Fprintf(&b, "- Code review was waived by a person: %s\n", oneLine(rep.Waived.Reason))
		for _, f := range rep.With(review.Blocking) {
			finding("Waived blocking finding: ", f)
		}
	}
	for _, f := range advisory {
		finding("", f)
	}
	for _, r := range failed {
		fmt.Fprintf(&b, "- Reviewer %s failed and did not review this change", r.Name)
		if r.Problem != "" {
			b.WriteString(": " + r.Problem)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// oneLine folds s's lines into one, so it stays one list item.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// lastURL returns the last line of out that is a URL: gh pr create prints the new PR's.
func lastURL(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, l := range slices.Backward(lines) {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") {
			return l
		}
	}
	return ""
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
