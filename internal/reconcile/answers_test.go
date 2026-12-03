package reconcile_test

import (
	"context"
	"testing"

	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
)

type relay struct{ calls int }

func (r *relay) DeliverAnswers(context.Context) []reconcile.Outcome {
	r.calls++
	return []reconcile.Outcome{{Kind: reconcile.DeliverAnswer, ID: id(1)}}
}

func TestPassDeliversAnswers(t *testing.T) {
	root := t.TempDir()
	writeTicket(t, root, 1, ticket.InProgress)
	rl := &relay{}
	r := &reconcile.Reconciler{Config: newConfig(root, 3), Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{root}, Answers: rl}
	p := r.Pass(t.Context())
	if rl.calls != 1 || len(p.Done) == 0 || p.Done[len(p.Done)-1].Kind != reconcile.DeliverAnswer {
		t.Errorf("calls %d, done %+v", rl.calls, p.Done)
	}
}
