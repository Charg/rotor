package reconcile_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// cannedGH answers gh with canned output keyed by the joined args.
type cannedGH map[string]string

func (g cannedGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	out, ok := g[strings.Join(args, " ")]
	if !ok {
		return nil, &unexpected{strings.Join(args, " ")}
	}
	return []byte(out), nil
}

type unexpected struct{ args string }

func (u *unexpected) Error() string { return "unexpected gh " + u.args }

// A merged PR moves its review feature to done, and the next pass reaps it.
func TestReviewMergedThenReaped(t *testing.T) {
	root := testutil.GitRepo(t)
	testutil.Git(t, root, "remote", "add", "origin", "https://example.invalid/o/r.git")
	testutil.Git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	testutil.Git(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	const pr = "https://github.com/o/r/pull/9"
	writeFeature(t, root, 1, ticket.Review, `pr: "`+pr+`"`)
	writeTicket(t, root, 1, 1, ticket.Done)
	cfg := newConfig(root, 3)
	cfg.MergePolicy = config.MergePR
	wt := worktreeOf(cfg, 1)

	fx := &fakeEffects{reap: "worktree 00001"}
	r := &reconcile.Reconciler{
		Config: cfg, Core: hctest.New(), Effects: fx, Git: worktrees{root, wt},
		Reviews: &review.Watcher{Config: cfg, Git: gitx.Git{}, GH: cannedGH{
			"pr view " + pr + " --json state,headRefOid,baseRefName,mergeable,mergeStateStatus,reviewDecision,autoMergeRequest": `{"state": "MERGED"}`,
		}},
	}
	p := r.Pass(t.Context())
	if p.Err != nil || len(p.Done) != 1 || p.Done[0].Err != nil {
		t.Fatalf("pass = %+v", p)
	}
	if s := status(t, root, 1); s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if !slices.ContainsFunc(p.Next, func(a reconcile.Action) bool { return a.Kind == reconcile.Reap && a.ID == id(1) }) {
		t.Fatalf("next = %v, want a reap", p.Next)
	}
	r.Pass(t.Context())
	if got := fx.Calls(); !slices.Equal(got, []string{"reap 00001"}) {
		t.Fatalf("calls = %q", got)
	}
}
