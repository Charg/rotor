package merge

import (
	"context"
	"fmt"
	"strings"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

// previewGate holds t's merge until the preview at its branch head has built (or the head needs
// none), with [preview] on in its repo: ready says the merge may go on. A failed build at the head
// sends t back to its worker like failing checks (previewBounce), and bounced says so. Without
// [preview] it is always ready.
func (w *Watcher) previewGate(ctx context.Context, t subject) (ready, bounced bool, err error) {
	if !w.Config.Preview.Enabled() {
		return true, false, nil
	}
	head, err := w.Git.Rev(ctx, w.Config.Root, "refs/heads/"+t.Branch)
	if err != nil {
		return false, false, err
	}
	rec, err := preview.Load(w.data(), t.ID)
	if err != nil {
		return false, false, err
	}
	switch rec.Gate(head) {
	case preview.GateReady:
		return true, false, nil
	case preview.GateFailed:
		return false, true, w.previewBounce(ctx, t, head, rec.Attempt.Tail)
	}
	return false, false, nil
}

// previewBounce sends t back to its worker for the failed preview build at head (tail its reason
// and output): in-progress with the tail, an attempt against max_attempts, or failed once they are
// spent. The attempt is marked bounced first (preview.MarkBounced), so the gate never sends it
// back twice and the reconciler builds the head again once the job returns to merging.
func (w *Watcher) previewBounce(ctx context.Context, t subject, head, tail string) error {
	data := w.data()
	limit := w.Config.MaxAttempts
	short := preview.Short(head)
	if t.Attempts >= limit {
		if err := preview.MarkBounced(data, t.ID, head); err != nil {
			return err
		}
		_, err := t.move(data, ticket.Failed,
			fmt.Sprintf("preview build of %s failed after %d attempts (max_attempts %d): %s", short, t.Attempts, limit, preview.FirstLine(tail)), change{})
		return err
	}
	n := t.Attempts + 1
	text := grade.JobChecksFeedback(n, limit, PreviewFeedback(head, tail)) + w.releasedNote(t)
	note, err := w.deliverBounce(ctx, t, text)
	if err != nil {
		return err
	}
	if err := preview.MarkBounced(data, t.ID, head); err != nil {
		return err
	}
	noPR := ""
	_, err = t.move(data, ticket.InProgress, fmt.Sprintf("preview build of %s failed, attempt %d/%d: %s", short, n, limit, preview.FirstLine(tail))+note,
		change{PR: &noPR, Attempts: n})
	return err
}

// PreviewFeedback is what a worker is told when the preview build of its branch at head failed,
// tail being the failure and its output's last lines.
func PreviewFeedback(head, tail string) string {
	return fmt.Sprintf("The [preview] build of the job's branch at %s failed, so the job can't merge until it builds. "+
		"Make it build (run the [preview] build commands in rotor.toml from your worktree to reproduce it).\n\n`~\n%s\n`~\n",
		preview.Short(head), strings.TrimSpace(tail))
}
