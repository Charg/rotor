package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/mod"
)

// TestMain clears the worker, grader and role environment, so the tests see a human caller unless
// they set it, even when a rotor worker, grader or mgmt runs them.
//
// It also points $XDG_DATA_HOME at a directory of its own, so no test reaches the user's data
// directory; testutil.GitRepo gives each test a fresh one.
func TestMain(m *testing.M) {
	for _, k := range []string{envJob, "ROTOR_TICKET", envGrading, role.Env, home.ProjectEnv} {
		_ = os.Unsetenv(k)
	}
	dir, err := os.MkdirTemp("", "rotor-data-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("XDG_DATA_HOME", dir)
	// and $XDG_CONFIG_HOME, so no project.toml of the user's is found.
	_ = os.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	// and the herdr app's folder, which doctor reads.
	_ = os.Setenv(mod.HomeEnv, filepath.Join(dir, "herdr-app"))
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// dataDir is the data directory (config.Config.Data) of the project whose main checkout is repo.
func dataDir(t *testing.T, repo string) string {
	t.Helper()
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Data
}

// TestOpenMultiRepoProject: a project.toml listing two checkouts is found from either, each
// command getting its own checkout's repo config, and its data directory is never claimed.
func TestOpenMultiRepoProject(t *testing.T) {
	api, web, _ := multiRepo(t)
	for dir, want := range map[string]string{api: "api", web: "web"} {
		a := &app{dir: dir, stdout: io.Discard, stderr: io.Discard}
		cfg, err := a.open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Repo != want || cfg.Root != dir || cfg.Project != "shop" || !cfg.MultiRepo() {
			t.Fatalf("from %s: repo %s, root %s, project %s", dir, cfg.Repo, cfg.Root, cfg.Project)
		}
		if owner, err := home.Owner(cfg.Data); err != nil || owner != "" {
			t.Fatalf("data directory claimed by %q (%v)", owner, err)
		}
	}
}

// multiRepo creates project "shop" (a project.toml) of two repos, api (the primary) and web, each
// a git repository, and returns both checkouts and the project's data directory.
func multiRepo(t *testing.T) (api, web, data string) {
	t.Helper()
	api, web = testutil.GitRepo(t), testutil.GitRepo(t)
	testutil.WriteFile(t, web, config.FileName, "verify = [\"npm test\"]\n")
	projects, err := config.ProjectsDir()
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(projects, "shop"), config.ProjectFileName,
		"[[repo]]\nname = \"api\"\npath = \""+api+"\"\n[[repo]]\nname = \"web\"\npath = \""+web+"\"\n")
	p, err := config.LoadProject(api)
	if err != nil {
		t.Fatal(err)
	}
	return api, web, p.Data
}
