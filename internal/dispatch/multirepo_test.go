package dispatch_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
)

// originAhead gives the repository at root a bare "origin" one commit ahead of it, and returns
// origin's tip.
func originAhead(t *testing.T, root string) string {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, root, "clone", "-q", "--bare", root, origin)
	testutil.Git(t, root, "remote", "add", "origin", origin)
	other := filepath.Join(t.TempDir(), "other")
	testutil.Git(t, root, "clone", "-q", origin, other)
	testutil.Git(t, other, "commit", "-q", "--allow-empty", "-m", "merged elsewhere")
	testutil.Git(t, other, "push", "-q", "origin", "main")
	testutil.Git(t, root, "fetch", "-q", "origin")
	testutil.Git(t, root, "remote", "set-head", "origin", "main")
	return testutil.Git(t, other, "rev-parse", "HEAD")
}

// TestDispatchTwoRepos: in a project of two repos, each job is dispatched in its own repo: its
// worktree cut from that repo's origin under that repo's worktree_root, with that repo's setup and
// worker command, and reap removes it from that repo.
func TestDispatchTwoRepos(t *testing.T) {
	e := newEnv(t)
	api, web := e.root, testutil.GitRepo(t)
	apiTip, webTip := originAhead(t, api), originAhead(t, web)

	apiCfg := e.d.Config
	apiCfg.WorktreeRoot = filepath.Join(t.TempDir(), "api-wt")
	apiCfg.Setup = []string{"echo api > setup.log"}
	webCfg := config.Default(web)
	webCfg.WorktreeRoot = filepath.Join(t.TempDir(), "web-wt")
	webCfg.Setup = []string{"echo web > setup.log"}
	webCfg.Worker.Command = []string{"codex"}
	p := config.NewProject(apiCfg, config.Repo{Name: "api", Config: apiCfg}, config.Repo{Name: "web", Config: webCfg})
	e.d.Config = p.Primary().Config
	testutil.WriteFile(t, e.root, "jobs/site-00002/spec.md", "---\nstatus: ready\nrepo: web\n---\n# site-00002 - The site\n")

	res1, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := e.d.DispatchJob(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		res       dispatch.Result
		root, dir string
		tip, log  string
		argv0     string
	}{
		{res1, api, apiCfg.WorktreeRoot, apiTip, "api\n", "claude"},
		{res2, web, webCfg.WorktreeRoot, webTip, "web\n", "codex"},
	} {
		if filepath.Dir(c.res.Worktree) != c.dir {
			t.Errorf("%s: worktree %s, want it under %s", c.res.ID, c.res.Worktree, c.dir)
		}
		if got := testutil.Git(t, c.res.Worktree, "rev-parse", "HEAD"); got != c.tip {
			t.Errorf("%s: branch starts at %s, want its origin's tip %s", c.res.ID, got, c.tip)
		}
		if got := testutil.Git(t, c.res.Worktree, "rev-parse", "--path-format=absolute", "--git-common-dir"); got != filepath.Join(c.root, ".git") {
			t.Errorf("%s: worktree of %s, want %s", c.res.ID, got, c.root)
		}
		if b, err := os.ReadFile(filepath.Join(c.res.Worktree, "setup.log")); err != nil || string(b) != c.log {
			t.Errorf("%s: setup.log = %q, %v; want %q", c.res.ID, b, err, c.log)
		}
		var run hc.RunParams
		for _, call := range e.core.CallsTo("terminal.run") {
			if rp := call.(hc.RunParams); rp.Name == c.res.Name {
				run = rp
			}
		}
		if len(run.Argv) == 0 || run.Argv[0] != c.argv0 || run.Env[dispatch.EnvRoot] != c.root {
			t.Errorf("%s: worker run %q with %s=%s, want %s in %s", c.res.ID, run.Argv, dispatch.EnvRoot, run.Env[dispatch.EnvRoot], c.argv0, c.root)
		}
	}
	if prompt := e.core.CallsTo("terminal.send"); !slices.ContainsFunc(prompt, func(c any) bool {
		return strings.Contains(c.(hc.SendParams).Text, "works in the repo web alone, whose main checkout is "+web)
	}) {
		t.Error("no worker prompt names the web repo")
	}

	res, err := e.d.Reap(t.Context(), 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Worktree != res2.Worktree || res.Root != web {
		t.Errorf("reaped %s in %s, want %s in %s", res.Worktree, res.Root, res2.Worktree, web)
	}
	if _, err := os.Stat(res2.Worktree); !os.IsNotExist(err) {
		t.Errorf("web's worktree left behind (%v)", err)
	}
	if ok, _ := (gitx.Git{}).BranchExists(t.Context(), web, res2.Branch); ok {
		t.Errorf("branch %s left in web", res2.Branch)
	}
	if _, err := os.Stat(res1.Worktree); err != nil {
		t.Errorf("api's worktree gone too: %v", err)
	}
}
