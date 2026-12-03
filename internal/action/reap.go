package action

import (
	"context"
	"strings"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// Reap removes feature serial's terminals, tabs, worktree and local branch with d, and then its PR
// snapshot (`rotor reap`, board key D), refusing an active feature unless force. It returns what it removed and a line
// describing it ("00004: removed terminals t169; tabs 3; …", "00004: removed nothing"); the line is
// "" when it failed before removing anything. The caller holds the board lock: rotor reap takes it,
// and the board already holds it.
func Reap(ctx context.Context, d *dispatch.Dispatcher, serial int, force bool) (dispatch.ReapResult, string, error) {
	res, err := d.Reap(ctx, serial, force)
	if err == nil {
		err = review.RemovePRSnapshot(d.Config.Root, ticket.FeatureID(serial))
	}
	var removed []string
	if len(res.Terminals) > 0 {
		removed = append(removed, "terminals "+strings.Join(res.Terminals, ", "))
	}
	if len(res.Tabs) > 0 {
		removed = append(removed, "tabs "+strings.Join(res.Tabs, ", "))
	}
	if res.Worktree != "" {
		removed = append(removed, "worktree "+res.Worktree)
	}
	if res.Branch != "" {
		removed = append(removed, "branch "+res.Branch)
	}
	if len(removed) == 0 && err == nil {
		removed = append(removed, "nothing")
	}
	if len(removed) == 0 {
		return res, "", err
	}
	return res, feature.FormatSerial(serial) + ": removed " + strings.Join(removed, "; "), err
}
