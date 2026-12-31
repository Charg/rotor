package merge_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// repoGH answers gh by the directory it runs in: each repo its own fake.
type repoGH map[string]*fakeGH

func (g repoGH) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	for root, gh := range g {
		if config.SamePath(root, dir) {
			return gh.Run(ctx, dir, args...)
		}
	}
	return nil, &unexpectedDir{dir}
}

type unexpectedDir struct{ dir string }

func (e *unexpectedDir) Error() string { return "gh run in an unexpected directory " + e.dir }

// TestWatchFailedInJobRepo: a failed job in the second repo has its PR read, and its branch's
// commits kept, in that repo.
func TestWatchFailedInJobRepo(t *testing.T) {
	api, web, primary := twoRepoProject(t, config.MergePR, config.MergeLocal)
	writeJob(t, web.Data, ticket.Failed, "repo: web", prLine)
	webGH := &fakeGH{replies: map[string]ghReply{viewState: prAt("MERGED", testutil.Git(t, web.Root, "rev-parse", "main"))}}
	apiGH := &fakeGH{}
	w := &merge.Watcher{Config: primary, Git: gitx.Git{}, GH: repoGH{api.Root: apiGH, web.Root: webGH}}
	if _, err := w.WatchFailed(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if s := status(t, web.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if len(webGH.calls) != 1 || len(apiGH.calls) != 0 {
		t.Fatalf("gh calls in web %v, in api %v; want one in web", webGH.calls, apiGH.calls)
	}
	if !branchExists(t, web.Root, "rotor/backup/00001") || branchExists(t, api.Root, "rotor/backup/00001") {
		t.Fatal("the branch wasn't backed up in web alone")
	}
}

// twoRepoProject is project "proj" of repo api (the primary, its own merge policy, no remote)
// and repo web (the job's, under policy webPolicy), with job 00001 in web in merging.
func twoRepoProject(t *testing.T, apiPolicy, webPolicy string) (api, web config.Config, primary config.Config) {
	t.Helper()
	web = project(t, webPolicy, ticket.Merging, "repo: web")
	api = config.Default(testutil.GitRepo(t))
	api.Data, api.MergePolicy = web.Data, apiPolicy
	p := config.NewProject(api, config.Repo{Name: "api", Config: api}, config.Repo{Name: "web", Config: web})
	return p.Repos[0].Config, p.Repos[1].Config, p.Primary().Config
}

// TestWatchMergeInJobRepo: a job in the second repo is pushed to and opens its PR in that repo,
// with that repo's merge policy (auto, while the primary's is local) and its host for gh api.
func TestWatchMergeInJobRepo(t *testing.T) {
	api, web, primary := twoRepoProject(t, config.MergeLocal, config.MergeAuto)
	bare := withRemote(t, web.Root)
	const gheURL = "https://ghe.example.com/o/web/pull/7"
	webGH := &fakeGH{replies: map[string]ghReply{
		listCmd:     {out: "[]"},
		"pr create": {out: gheURL + "\n"},
		viewRepo:    {out: `{"url":"https://ghe.example.com/o/web"}`},
		"api --hostname ghe.example.com repos/{owner}/{repo}/rules/branches/main": {out: withRules},
		"pr merge " + gheURL + " --auto --squash":                                 {},
	}}
	apiGH := &fakeGH{replies: map[string]ghReply{viewRepo: {out: `{"url":"https://github.com/o/api"}`}}}
	w := &merge.Watcher{Config: primary, Git: gitx.Git{}, GH: repoGH{api.Root: apiGH, web.Root: webGH}}
	if _, err := w.WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if got, want := testutil.Git(t, bare, "rev-parse", branch), testutil.Git(t, web.Root, "rev-parse", branch); got != want {
		t.Fatalf("pushed %s = %s to web's origin, want %s", branch, got, want)
	}
	if webGH.called("pr create") == nil || webGH.called("pr merge") == nil {
		t.Fatalf("web's gh calls %v: want a PR opened with auto-merge", webGH.calls)
	}
	if len(apiGH.calls) > 0 {
		t.Fatalf("gh ran in api: %v", apiGH.calls)
	}
	if tk := status(t, web.Data); tk.PR != gheURL || tk.Status != ticket.Merging {
		t.Fatalf("job pr %q status %s", tk.PR, tk.Status)
	}
}

// TestRepoHostPerRepo: each repo's host is its own.
func TestRepoHostPerRepo(t *testing.T) {
	api, web := t.TempDir(), t.TempDir()
	gh := repoGH{
		api: &fakeGH{replies: map[string]ghReply{viewRepo: {out: `{"url":"https://github.com/o/api"}`}}},
		web: &fakeGH{replies: map[string]ghReply{viewRepo: {out: `{"url":"https://ghe.example.com/o/web"}`}}},
	}
	for dir, want := range map[string]string{api: "github.com", web: "ghe.example.com"} {
		if host, err := doctor.RepoHost(t.Context(), gh, dir); err != nil || host != want {
			t.Errorf("RepoHost(%s) = %q, %v; want %s", dir, host, err, want)
		}
	}
}

// TestMergeLocalInJobRepo: a local merge of a job in the second repo merges into that repo's
// default branch, under that repo's policy (local, while the primary's is pr).
func TestMergeLocalInJobRepo(t *testing.T) {
	api, web, primary := twoRepoProject(t, config.MergePR, config.MergeLocal)
	apiHead := testutil.Git(t, api.Root, "rev-parse", "HEAD")
	tip := testutil.Git(t, web.Root, "rev-parse", branch)
	res, err := merge.MergeLocal(t.Context(), gitx.Git{}, primary, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if head := testutil.Git(t, web.Root, "rev-parse", "main"); head != tip || res.Commit != tip {
		t.Fatalf("web's main at %s, want the branch tip %s", head, tip)
	}
	if got := testutil.Git(t, api.Root, "rev-parse", "HEAD"); got != apiHead {
		t.Fatal("api's main moved")
	}
	if s := status(t, web.Data).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if !strings.Contains(res.Event.Detail, "fast-forwarded main") {
		t.Fatalf("event %+v", res.Event)
	}
}
