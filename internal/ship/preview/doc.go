// Package preview is a merging job's preview: its record, artifacts, environment and teardown
// ([preview] in rotor.toml, config.Preview). It imports no rotor package that does work (only
// config, events, hook, home, ticket), so internal/dispatch's reap and internal/merge's gate can
// read it; internal/ship builds and delivers previews and is the only package that writes a
// build's or delivery's progress into the record.
//
// A job's preview record is <data>/state/preview/<NNNNN>.json (Path): the job's repo, the latest
// build Attempt (building, built, failed with the output's tail, or skipped because the job's diff
// matches no [preview] when glob), the head whose artifacts are kept (Built), the pending
// Delivery with its retry state, a person's Request for a rebuild, and the claims lost in a row
// (LostStarts). Previews are keyed by branch head: an attempt's SHA is the head it built, so a
// restart never builds the same head twice. Update writes it under the ticket lock and only when
// its content changes (any write under state/ wakes the reconciler).
//
// Gate is what the merge watcher asks before it opens a PR, enables auto-merge or sends the local
// accept notice: with previews on, only a build (or a skip) at the job's current head lets it go
// on (GateReady); a failed build at the head not yet sent back is GateFailed, which sends the job
// back to its worker and marks the attempt Bounced (MarkBounced); anything else waits. A failed
// attempt that was sent back is built again once the job returns to merging.
//
// A job's artifacts are ArtifactsDir (config.PreviewArtifacts/<NNNNN>): only the current head's
// build, renamed there from StagingDir once it passed. Env is the environment build, deliver and
// teardown commands get. Finish, called by the reap of a done or failed job (dispatch.ReapWith,
// after the job's terminals and previewers are closed, before its worktree goes), runs [preview]
// teardown once (when a build ever ran), then deletes the job's artifacts and record; a failed
// teardown is a note, never retried. RequestBuild and Redeliver are a person's requests (rotor
// preview, rotor preview deliver, the board's V and U), refused unless the job is merging in a
// repo with [preview] on (Requestable).
//
// Events are logged as "preview: ..." on the job's own key (Log).
package preview
