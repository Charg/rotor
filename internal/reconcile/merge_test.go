package reconcile_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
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

// A merged PR moves its merging job to done, and the next pass reaps it.
func TestMergeMergedThenReaped(t *testing.T) {
	root := testutil.GitRepo(t)
	testutil.Git(t, root, "remote", "add", "origin", "https://example.invalid/o/r.git")
	testutil.Git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	testutil.Git(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	const pr = "https://github.com/o/r/pull/9"
	writeJob(t, root, 1, ticket.Merging, `pr: "`+pr+`"`)
	writeTicket(t, root, 1, 1, ticket.Done)
	cfg := newConfig(root, 3)
	cfg.MergePolicy = config.MergePR
	wt := worktreeOf(cfg, 1)

	fx := &fakeEffects{reap: "worktree 00001"}
	r := &reconcile.Reconciler{
		Config: cfg, Core: hctest.New(), Effects: fx, Git: worktrees{root, wt},
		Merger: &merge.Watcher{Config: cfg, Git: gitx.Git{}, GH: cannedGH{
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

// prefixGH answers gh from the reply whose key is the longest prefix of the joined args, per
// repo (the directory it runs in), and records every call.
type prefixGH struct {
	mu      sync.Mutex
	replies map[string]map[string]string
	calls   map[string][]string
}

func (g *prefixGH) Run(_ context.Context, dir string, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	joined := strings.Join(args, " ")
	for root, replies := range g.replies {
		if !config.SamePath(root, dir) {
			continue
		}
		g.calls[root] = append(g.calls[root], joined)
		best, found := "", false
		for k := range replies {
			if strings.HasPrefix(joined, k) && len(k) >= len(best) {
				best, found = k, true
			}
		}
		if !found {
			return nil, &unexpected{joined}
		}
		return []byte(replies[best]), nil
	}
	return nil, &unexpected{dir + ": " + joined}
}

func (g *prefixGH) set(root, key, out string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.replies[root][key] = out
}

func (g *prefixGH) count(root, prefix string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls[root] {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// remoteRepo is a git repository whose origin/main is its HEAD, as merge.Resolve wants it.
func remoteRepo(t *testing.T, url string) string {
	t.Helper()
	root := testutil.GitRepo(t)
	testutil.Git(t, root, "remote", "add", "origin", url)
	testutil.Git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	testutil.Git(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	return root
}

// openPR is gh's view of an open PR at head that GitHub reports CLEAN: a base that doesn't
// require branches to be up to date never says BEHIND.
func openPR(head string) string {
	return `{"state": "OPEN", "headRefOid": "` + head + `", "baseRefName": "main", "mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN"}`
}

// compared is the compare API's trimmed reply: behind by n commits of the base at tip.
func compared(n int, tip string) string {
	return fmt.Sprintf(`{"behind_by": %d, "base_commit": {"sha": %q}}`, n, tip)
}

// When a job's PR lands, the next pass finds the repo's other merging PR behind the new base tip
// and updates its branch, once; a merging job in another repo of the project is left alone. No
// same-pass reaction is needed: the landing's own writes wake the next pass
// (TestWatchFilesWakesOnJobDone), and every pass watches every merging job.
func TestLandingUpdatesBehindPRsNextPass(t *testing.T) {
	const (
		prA = "https://github.com/o/api/pull/1"
		prB = "https://github.com/o/api/pull/2"
		prC = "https://github.com/o/web/pull/3"
	)
	apiRoot := remoteRepo(t, "https://example.invalid/o/api.git")
	webRoot := remoteRepo(t, "https://example.invalid/o/web.git")
	api := newConfig(apiRoot, 3)
	api.MergePolicy = config.MergePR
	web := config.Default(webRoot)
	web.Data, web.MergePolicy = apiRoot, config.MergePR
	cfg := config.NewProject(api, config.Repo{Name: "api", Config: api}, config.Repo{Name: "web", Config: web}).Primary().Config

	writeJob(t, apiRoot, 1, ticket.Merging, `pr: "`+prA+`"`)
	writeJob(t, apiRoot, 2, ticket.Merging, `pr: "`+prB+`"`)
	writeJob(t, apiRoot, 3, ticket.Merging, `pr: "`+prC+`"`, "repo: web")
	for serial := 1; serial <= 3; serial++ {
		writeTicket(t, apiRoot, serial, 1, ticket.Done)
	}

	const (
		view     = " --json state,headRefOid,baseRefName,mergeable,mergeStateStatus,reviewDecision,autoMergeRequest"
		checks   = `[{"name": "test", "state": "PENDING", "bucket": "pending", "workflow": "ci"}]`
		reviews  = `{"data": {"viewer": {"login": "rotor-bot"}, "repository": {"pullRequest": {}}}}`
		compareB = "api --hostname github.com repos/o/api/compare/main...bbb2222"
		compareC = "api --hostname github.com repos/o/web/compare/main...ccc3333"
	)
	gh := &prefixGH{calls: map[string][]string{}, replies: map[string]map[string]string{
		apiRoot: {
			"pr view " + prA + view: openPR("aaa1111"),
			"pr view " + prB + view: openPR("bbb2222"),
			compareB:                compared(0, "base111"),
			"api --hostname github.com repos/o/api/compare/main...aaa1111": compared(0, "base111"),
			"pr checks":        checks,
			"api graphql":      reviews,
			"pr update-branch": "",
		},
		webRoot: {
			"pr view " + prC + view: openPR("ccc3333"),
			compareC:                compared(0, "webbase"),
			"pr checks":             checks,
			"api graphql":           reviews,
			"pr update-branch":      "",
		},
	}}
	fx := &fakeEffects{reap: "worktree 00001"}
	r := &reconcile.Reconciler{
		Config: cfg, Core: hctest.New(), Effects: fx,
		Git:    repoWorktrees{apiRoot: {apiRoot}, webRoot: {webRoot}},
		Merger: &merge.Watcher{Config: cfg, Git: gitx.Git{}, GH: gh},
	}
	pass := func() {
		t.Helper()
		p := r.Pass(t.Context())
		if p.Err != nil {
			t.Fatalf("pass = %+v", p)
		}
		for _, d := range p.Done {
			if d.Err != nil {
				t.Fatalf("%s: %v", d.ID, d.Err)
			}
		}
	}

	// Both of api's PRs are up to date; nothing is updated.
	pass()
	if n := gh.count(apiRoot, "pr update-branch"); n != 0 {
		t.Fatalf("update-branch ran %d times before anything landed", n)
	}

	// A lands: GitHub merges it, and api's main moves on, so B is now behind.
	gh.set(apiRoot, "pr view "+prA+view, `{"state": "MERGED"}`)
	pass()
	if s := status(t, apiRoot, 1); s != ticket.Done {
		t.Fatalf("00001 is %s, want done", s)
	}
	gh.set(apiRoot, compareB, compared(1, "base222"))

	// The next pass updates B's branch, once.
	pass()
	if n := gh.count(apiRoot, "pr update-branch "+prB); n != 1 {
		t.Fatalf("update-branch of B ran %d times on the pass after A landed, want 1", n)
	}
	pass()
	if n := gh.count(apiRoot, "pr update-branch "+prB); n != 1 {
		t.Fatalf("update-branch of B ran %d times at the same head and base, want 1", n)
	}
	if rec, err := os.ReadFile(merge.MergeRecordPath(apiRoot, id(2))); err != nil || !strings.Contains(string(rec), "base222") {
		t.Fatalf("B's merge record %s, %v: want it updated for base222", rec, err)
	}

	// web's job was watched every pass, in web, and never updated.
	if n := gh.count(webRoot, "pr view "+prC); n != 4 {
		t.Fatalf("C's PR read %d times, want once a pass", n)
	}
	if n := gh.count(webRoot, "pr update-branch"); n != 0 {
		t.Fatalf("update-branch ran %d times in web", n)
	}
	if n := gh.count(apiRoot, "pr update-branch "+prC); n != 0 {
		t.Fatal("C updated through api")
	}
}
