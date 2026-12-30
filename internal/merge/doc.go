// Package merge takes a satisfied job from merging to done according to merge_policy, with one PR
// for the whole job: titled after the job, its body lists each ticket with its commits (JobBody).
// Jobs are given as their ticket.JobID.
//
// With merge_policy pr or auto, Watcher (the reconciler's merge hook) pushes the job's branch,
// opens a PR for it (or adopts the one already open for that head branch), enables auto-merge for
// auto when doctor's safety check passes, and then polls the PR: merged → done, closed → failed,
// and while it is open: a PR behind its base is updated once per head, required checks that fail
// even after one rerun send the job back to its worker (in-progress), counted against max_attempts,
// and a conflict with the base or a review requesting changes sends it back as a PR round, counted
// against max_pr_rounds. With merge_policy local, or pr/auto in a repository with no remote, the
// job waits in merging until a person accepts it, and MergeLocal lands its branch on the default
// branch in the main checkout (one squashed commit with local_squash). The reconciler reaps done
// jobs afterwards.
//
// A merging job's subject carries its repo's config, which the Watcher (action WatchMerge) and the
// local merge work with, so pushes, PRs, gh calls and doctor.RepoHost go to that repo. A gh api
// call passes --hostname: the repo's host, or a PR URL's (splitPR). Stays in merging are counted by
// MergingRound, the board's and the watcher's one rule. The PR body's "## Tracker" section is
// TrackerSection, and it ends with "## Review notes" (ReviewNotes) when the approving report has
// advisory findings, failed reviewers or a waiver. Workers never comment on PRs.
//
// PR reviews are read only while respond_to_reviews (default on): a review on the PR's head not yet
// sent (MergeRecord.Reviews), requesting changes or only commenting, whatever reviewDecision says,
// with a body or an unresolved thread it started, is a PR round (unsentReviews). Reviews by the
// account rotor's gh runs as (the query's viewer) are rotor's own replies and never count. Only
// trusted authors' reviews and thread comments count (trusted: authorAssociation OWNER, MEMBER or
// COLLABORATOR, or a login in trusted_reviewers, where an entry ending in [bot] matches only a Bot
// account): on a public repository anyone can review. While a round's replies aren't all posted, no
// new review round starts.
//
// A review PR round asks the worker to triage each point (fixed, declined or asked, grade.Verdict*)
// and write one reply per point, keyed by the thread's or review's node ID, to
// state/replies/<NNNNN>.json (RepliesPath, parsed only by ParseReplies). The round's points are
// recorded at the bounce (MergeRecord.Replies), so `rotor job submit` checks the file with no
// network (CheckReplies, called from cmd/rotor because internal/job can't import this package)
// until the job is back in merging. The round keeps the message it sent (ReplyRound.Message), and
// submit's refusal includes it, because a worker dispatched after the bounce never got it.
//
// Replies are posted only by rotor, from the replies file, once the next push has re-adopted the PR
// ((*Watcher).postReplies): one reply per inline thread, one PR comment for review bodies, then `gh
// pr edit --add-reviewer` for each reviewer who requested changes (a failure is a note in the
// detail). Each posted key is recorded in MergeRecord.Replies so a restart never posts twice. A
// failure to post never stops the PR being watched (postNote notes it and poll runs). It is retried
// on time, not passes (ReplyRound.NextTry, backoff from postRetryBase), because a failure's own
// writes wake the next pass at once; the rest are given up after postGiveUpAfter, and review is
// still re-requested.
//
// A merging job holds while any job in its spec's merges_after isn't done (WaitingOn, the subject's
// waiting, read by find): no rerun or send-back of failing checks, no auto-merge, no stall (its
// clock starts when the wait ends) and no local accept (WaitError); conflicts and PR reviews still
// send it back. trackWait keeps the wait in MergeRecord.WaitingOn, logs its start and end once
// each, and at the end clears the checks record's head so checkPR reruns failed checks once, and
// enables auto-merge under auto. A new merging step that merges, reruns, bounces for checks or
// escalates checks len(t.waiting). The board shows "waiting on <NNNNN>" and a failed dependency is
// a callout ((*Model).mergeWaiting).
//
// Required checks that were only cancelled (none failed) are infrastructure, not the worker's:
// checkPR reruns them up to MaxCancelledReruns times per head (ChecksRecord.Cancelled), never
// bounces the job and spends no attempt. Cancelled again past that, or not rerunnable, it logs
// escalate.CancelledDetail once per head (GaveUp) and leaves the job in merging, where its stall
// timer runs; internal/escalate turns it into `rotor: cancelled <NNNNN>`. A failure gets its one
// rerun (cancelled checks beside it rerun too), then bounces with only the failed checks. The board
// shows CancelledLabel while it reruns them.
//
// A PR is behind when GitHub says BEHIND or the compare API (`gh api --hostname <host>
// repos/<o>/<r>/compare/<base>...<head>`, (*Watcher).compare) says behind_by > 0, so it is found
// whatever the base's branch protection says. updateBranch runs `gh pr update-branch` once per
// (head, base tip) pair (MergeRecord.Updated, UpdatedBase): a landing moves the base, and the next
// pass updates every other behind PR of the repo. A failed compare counts as not behind and is
// logged once per head (MergeRecord.CompareFailed).
//
// Every send-back from merging (conflict and PR review through prBounce, failing checks through
// bounce) appends (*Watcher).releasedNote: the active jobs of the job's repo whose declared touches
// overlap its own (job.Overlap; only a diff_holds release lets one start), each with its touches
// (grade.ReleasedNote), and to keep out of them or raise a `rotor concern`. With none the message
// is unchanged.
//
// A local accept (MergeLocal, board key m, `rotor job merge`) lands one target commit: with
// local_squash a new commit on HEAD (gitx.Git.MergeTree and CommitTree, message CommitTitle, the PR
// body from jobBody and a `Rotor-Job: <NNNNN>` trailer), otherwise the branch tip or a confirmed
// two-parent merge commit. The target is built without touching the main checkout, saved in the
// merge record (MergeRecord.Landing) before anything moves, and only then is the checkout
// fast-forwarded to it (`git merge --ff-only <target>`): never `git merge` into the checkout
// itself. A rerun whose recorded target is in HEAD only finishes the done transition; a new branch
// tip gets a new target. With local_push it first fetches and fast-forwards the default branch
// (syncBase; local commits the remote lacks are a *BaseAheadError), then pushes the target
// (gitx.Git.PushCommit, never forced; a rejection is *RemoteMovedError) before the checkout moves,
// so a crash after the push is finished by the next run's fetch. A conflict changes nothing:
// MergeLocal records it (MergeRecord.LocalConflict, with the stay in merging) and logs it once, and
// the watcher's next pass sends the job back through prBounce (a PR round, counted against
// max_pr_rounds) with grade.JobConflictFeedback of no URL. The CLI and board never send to
// terminals themselves.
//
// Under local_accept = "auto" (config.AcceptAuto; ask Config.AutoAccept, never the keys) the
// watcher lands a merging job itself ((*Watcher).autoLand) through the local accept's own landing
// (mergeLocal, merge commits confirmed) with a push gate (pushGate, prePush) a person's accept
// never has. Its progress is the merge record's Auto (AutoLand, per stay in merging, written only
// on change; State one of the Auto* states). The board shows AutoStatus of it (Files.Autos,
// LoadAutoLands; a record of an earlier stay counts as none) as a merging card's state and on the
// status line ((*Model).autoStatus), and m still offers a person's accept. A busy main checkout
// (*DirtyError, *BranchError, *BaseAheadError) waits, logged once per stay, and after stall_after
// from BusySince logs one "stalled:" per branch tip; a *RemoteMovedError retries next pass; any
// other refused push (*PushError) logs one "stalled:" per target and that target is never pushed
// again (AutoLand.PushFailed); a conflict bounces in the same pass (localConflict, which first
// stops a recorded pre-push verify, stopRecordedVerify). It lands only the commit that was
// approved: the branch tip must be the approving review report's SHA, else the head grading last
// found satisfied (grade.LoadGradedHead; it covers review off and a waived review), or the job
// holds (AutoUnapproved, approvedTip) with one "stalled:" per tip, since the worker stays live in
// merging. The check runs before the fetch and again in prePush on the tip the landing was built
// from (Landing.BranchTip), never only on a tip read earlier. An unapproved hold and a refused push
// are board callouts ((*Model).autoCallout, m merge).
//
// An auto-accept target built on a base the graded branch tip doesn't contain is pushed only after
// a satisfied pre-push verify (verifyGate, AutoLand.Verify, LandingVerify, one run per target):
// Verifier (the real one TerminalVerifier, wired on the board's Watcher.Verifier) runs `rotor grade
// verify --landing <NNNNN>` (grade.LandingVerifyArgs, no touches check, verdict to $ROTOR_VERDICT =
// LandingVerdictPath) in a terminal labelled hc.RoleVerifier (a Terminal.Judges() role) and
// hc.LabelJob, tab v-<NNNNN>, in dispatch.LandingWorktree (config.LandingName is a reserved
// reviewer name; made and removed with AddReviewWorktree and RemoveReviewWorktree, so leftovers,
// reap and resume treat it as a review worktree; reconcile.Stale leaves a merging job's alone). A
// needs-revision verdict sends the job back like failing checks (an attempt against max_attempts,
// feedback sent once, LandingVerify.Sent); a run that ends with no verdict logs one "stalled:" per
// target and pushes nothing. The run is stopped on app.Rollback in every outcome. A person's accept
// never verifies.
//
// With [preview] on in the job's repo, the PR (and so auto-merge) under pr/auto, and the accept
// notice and auto-accept under local, wait until the job's preview at its branch head has built
// or was skipped (previewGate, preview.Record.Gate): the reconciler builds it (internal/ship). A
// failed build at the head sends the job back like failing checks (previewBounce: in-progress with
// PreviewFeedback and the output's tail, an attempt against max_attempts, failed once they are
// spent), after marking the attempt bounced so it is sent once and built again when the job
// returns to merging. A person's accept (MergeLocal) and a PR already recorded don't wait.
//
// A failed job keeps its pr, and a person may merge that PR by hand: (*Watcher).WatchFailed (the
// reconciler's WatchFailed action) reads it at most once every FailedCheckEvery, whatever the
// merge_policy, and moves the job failed → done when it is merged ("PR merged outside rotor:
// <url>"); open or closed, the job stays failed. The spacing is a FailedRecord under
// state/failed-pr/, written before gh runs so a failing gh is spaced too. FailedCheckAt says, with
// no network, when a job's next check is due. It never pushes, reruns or bounces anything.
// The reaper deletes a done job's branch and worktree as merged, but a retry can leave work the
// merged PR never had, so nothing moves to done before keepWork: commits the PR's head lacks stay on
// a backup branch (dispatch.BackupBranch), named in the move's detail, and a worktree with
// uncommitted changes keeps the job failed until a person commits or discards them. A detail or an
// error is logged only when it changes (FailedRecord.Note).
//
// Tests exercise git against a real repository with a bare origin (merge_test.go); canned gh output
// is fine. The gh fakes answer by the joined arguments, so a new gh call on an existing path needs
// a canned reply in every test that reaches it: add it to the shared helpers (compareCmd), not test
// by test.
package merge
