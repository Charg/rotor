package action

import (
	"context"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// MergePreview checks that the review ticket id (or feature, for a ticket.FeatureID) can be
// accepted locally and says how it would be merged: fast-forward, merge commit, or nothing left to
// merge. The board asks for confirmation with its Prompt.
func MergePreview(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID) (review.LocalMerge, error) {
	return review.PrepareLocal(ctx, git, cfg, id)
}

// Merge accepts the review ticket id, or feature for a ticket.FeatureID, locally (`rotor ticket
// merge`, board key m on a ticket or feature card): it merges the branch into the default branch in
// the main checkout, refusing a dirty checkout, and moves the ticket or feature to done; the
// reconciler reaps it. A branch that can't fast-forward gets a merge commit only with mergeCommit
// set; otherwise Merge returns a *review.DivergedError.
func Merge(ctx context.Context, git gitx.Git, cfg config.Config, id ticket.ID, mergeCommit bool) (review.LocalResult, error) {
	return review.MergeLocal(ctx, git, cfg, id, mergeCommit)
}
