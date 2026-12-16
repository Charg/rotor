package action

import (
	"context"
	"strings"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

// Reap removes job serial's terminals, tabs, worktree and local branch with d, and then its PR
// snapshot (`rotor reap`, board key D), refusing an active job unless opts.Active and backing a
// branch with commits up to rotor/backup/<NNNNN> unless opts.DropBranch
// ((*dispatch.Dispatcher).ReapWith). It returns what it removed and a line describing it ("00004:
// removed terminals t169; tabs 3; …; branch rotor/00004-x backed up to rotor/backup/00004",
// "00004: removed nothing"); the line is "" when it failed before removing anything. The caller
// holds the board lock: rotor reap takes it, and the board already holds it.
func Reap(ctx context.Context, d *dispatch.Dispatcher, serial int, opts dispatch.ReapOptions) (dispatch.ReapResult, string, error) {
	res, err := d.ReapWith(ctx, serial, opts)
	if err == nil {
		err = merge.RemovePRSnapshot(d.Config.Data, ticket.JobID(serial))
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
	switch {
	case res.Backup != "":
		removed = append(removed, "branch "+res.Branch+" backed up to "+res.Backup)
	case res.Branch != "":
		removed = append(removed, "branch "+res.Branch)
	}
	if len(removed) == 0 && err == nil {
		removed = append(removed, "nothing")
	}
	if len(removed) == 0 {
		return res, "", err
	}
	if res.Digest != "" {
		removed = append(removed, res.Digest)
	}
	if res.Teardown != "" {
		removed = append(removed, res.Teardown)
	}
	return res, job.FormatSerial(serial) + ": removed " + strings.Join(removed, "; "), err
}
