package action

import (
	"context"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

// MergePreview checks that the merging job id (a ticket.JobID) can be accepted locally and says
// how it would land: a squash (local_squash), a fast-forward, a merge commit, or nothing left to
// merge. The board asks for confirmation with its Prompt.
func MergePreview(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID) (merge.LocalMerge, error) {
	return merge.PrepareLocal(ctx, git, cfg, id)
}

// Merge accepts the merging job id (a ticket.JobID) locally (`rotor job merge`, board key m on a
// job card): it lands the branch on the default branch in the main checkout (as one commit with
// local_squash), refusing a dirty checkout, and moves the job to done; the reconciler reaps it.
// Without local_squash a branch that can't fast-forward gets a merge commit only with mergeCommit
// set; otherwise Merge returns a *merge.DivergedError. A conflict returns a
// *merge.LocalConflictError and changes nothing.
func Merge(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID, mergeCommit bool) (merge.LocalResult, error) {
	return merge.MergeLocal(ctx, git, cfg, id, mergeCommit)
}
