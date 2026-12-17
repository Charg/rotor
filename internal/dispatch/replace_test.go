package dispatch_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// A worker whose session a usage limit bricked is replaced on the same branch and worktree with a
// fresh session: the old one is closed, the work is kept, the new prompt says a usage limit
// interrupted the worker before, and the job counts no redispatch and no attempt.
func TestReplaceJob(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Worker.Command = []string{"agent", "--session-id", "{session}"}
	first, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, first.Worktree, "wip.txt", "wip\n")
	old, err := dispatch.LoadRecord(e.root, feat1)
	e.must(err)

	res, err := e.d.ReplaceJob(t.Context(), 1, "bricked by the usage limit: worker "+first.Terminal+" (session "+old.Session+")")
	if err != nil {
		t.Fatal(err)
	}
	if !gone(t, e, first.Terminal) {
		t.Errorf("old worker %s still running", first.Terminal)
	}
	if res.Worktree != first.Worktree || res.Branch != first.Branch {
		t.Errorf("replaced in %s on %s, want %s on %s", res.Worktree, res.Branch, first.Worktree, first.Branch)
	}
	rec, err := dispatch.LoadRecord(e.root, feat1)
	e.must(err)
	if rec.Session == "" || rec.Session == old.Session || rec.Terminal != res.Terminal {
		t.Errorf("record = %+v, want a fresh session on %s (old %s)", rec, res.Terminal, old.Session)
	}
	if got := e.job(t); got.Status != ticket.InProgress || got.Worker != res.Terminal {
		t.Errorf("job = %s worker %q", got.Status, got.Worker)
	}
	evs, err := events.Read(e.root)
	e.must(err)
	last := evs[len(evs)-1]
	if last.From != string(ticket.InProgress) || last.To != string(ticket.InProgress) || !strings.HasPrefix(last.Detail, dispatch.ReplaceDetail+": ") ||
		!strings.Contains(last.Detail, old.Session) || !strings.Contains(last.Detail, rec.Session) {
		t.Errorf("last event = %+v", last)
	}
	if n := reconcile.Redispatches(evs)[feat1]; n != 0 {
		t.Errorf("%d redispatches counted, want 0", n)
	}
	for _, ev := range evs {
		if ev.Ticket == "00001" && ev.To != "" && ev.To != string(ticket.InProgress) {
			t.Errorf("job moved: %+v", ev)
		}
	}
	sent := e.core.Sent(res.Terminal)
	if len(sent) != 1 || !strings.Contains(sent[0], "The Claude account's usage limit interrupted the worker before you") ||
		strings.Contains(sent[0], "This job failed") || strings.Contains(sent[0], "died") {
		t.Errorf("prompt = %q", sent)
	}
}
