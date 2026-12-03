package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// mergeMsg carries a local merge that passed its checks, for the user to confirm.
type mergeMsg struct{ plan review.LocalMerge }

// merge checks, off the update loop, that the review ticket or feature (its ticket.FeatureID) id,
// now in status, can be accepted locally (a clean main checkout on the default branch,
// merge_policy local) and then asks to confirm the merge.
func (m *Model) merge(id ticket.ID, status ticket.Status) tea.Cmd {
	if status != ticket.Review {
		m.fail(fmt.Errorf("merge: %s is %s, not %s", id, status, ticket.Review))
		return nil
	}
	cfg := m.opts.Config
	if cfg.Root == "" {
		m.fail(fmt.Errorf("merge: this board has no project config"))
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), ActionTimeout)
		defer cancel()
		plan, err := action.MergePreview(ctx, gitx.Git{}, cfg, id)
		if err != nil {
			return NoticeMsg{Err: fmt.Errorf("merge: %w", err)}
		}
		return mergeMsg{plan: plan}
	}
}

// confirmMerge asks to confirm plan: a fast-forward, or a merge commit when the branch has
// diverged. Only y merges, and only as confirmed: a merge commit is never made for a fast-forward
// the user was asked about.
func (m *Model) confirmMerge(plan review.LocalMerge) {
	prompt := plan.Prompt()
	if plan.Warning != "" {
		prompt = plan.Warning + ". " + prompt
	}
	cfg, mergeCommit := m.opts.Config, !plan.FastForward && !plan.Merged
	m.ask(prompt, m.run("merge", func(ctx context.Context) (string, error) {
		res, err := action.Merge(ctx, gitx.Git{}, cfg, plan.ID, mergeCommit)
		if err != nil {
			return "", err
		}
		return res.String(), nil
	}))
}
