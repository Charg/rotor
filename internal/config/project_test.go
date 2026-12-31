package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

// projectHome points the config and data homes at fresh directories and returns the config one's
// projects directory.
func projectHome(t *testing.T) string {
	t.Helper()
	testutil.DataHome(t)
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	return filepath.Join(dir, "rotor", "projects")
}

func TestLoadProjectSingleRepo(t *testing.T) {
	projectHome(t)
	root := filepath.Join(t.TempDir(), "Web")
	testutil.Mkdir(t, root)
	testutil.WriteFile(t, root, config.FileName, "project = \"web\"\nmax_workers = 5\nverify = [\"just test\"]\n")
	p, err := config.LoadProject(root)
	if err != nil {
		t.Fatal(err)
	}
	want, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "web" || p.Path != "" || p.Multi() || len(p.Repos) != 1 || p.MaxWorkers != 5 || p.Data != want.Data {
		t.Fatalf("project = %+v", p)
	}
	cfg := p.Primary().Config
	if cfg.Root != root || cfg.MaxWorkers != 5 || !slices.Equal(cfg.Verify, want.Verify) || cfg.Repo != "web" || cfg.MultiRepo() {
		t.Fatalf("primary config = %+v", cfg)
	}
	if got, err := cfg.ForRepo(""); err != nil || got.Root != root {
		t.Fatalf("ForRepo(\"\") = %v, %v", got.Root, err)
	}
	if _, err := cfg.ForRepo("api"); err == nil || !strings.Contains(err.Error(), "no repo \"api\"") {
		t.Fatalf("ForRepo(api) = %v", err)
	}
	if len(p.Ignored()) != 0 {
		t.Fatalf("ignored = %v", p.Ignored())
	}
}

// twoRepos writes project.toml for project "shop", with repos api (primary) and web, and returns
// the projects directory and both checkouts.
func twoRepos(t *testing.T) (projects, api, web string) {
	t.Helper()
	projects = projectHome(t)
	base := t.TempDir()
	api = testutil.Mkdir(t, base, "api")
	web = testutil.Mkdir(t, base, "web")
	testutil.WriteFile(t, api, config.FileName, "project = \"api\"\nmax_workers = 9\nverify = [\"go test ./...\"]\nmerge_policy = \"local\"\nlocal_squash = true\nlocal_push = true\n")
	testutil.WriteFile(t, web, config.FileName, "verify = [\"npm test\"]\n[mgmt]\ncommand = [\"x\"]\n# an empty table sets nothing\n[planner]\n")
	testutil.WriteFile(t, filepath.Join(projects, "shop"), config.ProjectFileName, `
max_workers = 4
adhoc_weight = 2
stall_after = "2h"

[[repo]]
name = "api"
path = "`+api+`"

[[repo]]
name = "web"
path = "`+web+`"
`)
	return projects, api, web
}

func TestLoadProjectTwoRepos(t *testing.T) {
	projects, api, web := twoRepos(t)
	link := filepath.Join(t.TempDir(), "web-link")
	if err := os.Symlink(web, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{api, web, link} {
		p, err := config.LoadProject(dir)
		if err != nil {
			t.Fatalf("from %s: %v", dir, err)
		}
		if p.Name != "shop" || p.Path != filepath.Join(projects, "shop", config.ProjectFileName) || !p.Multi() {
			t.Fatalf("from %s: project %+v", dir, p)
		}
		if !slices.Equal(p.Names(), []string{"api", "web"}) || p.Primary().Name != "api" {
			t.Fatalf("repos = %v", p.Names())
		}
		a, w := p.Repos[0].Config, p.Repos[1].Config
		if a.Root != api || w.Root != web || !slices.Equal(a.Verify, []string{"go test ./..."}) || !slices.Equal(w.Verify, []string{"npm test"}) {
			t.Fatalf("repo configs: %+v / %+v", a, w)
		}
		if a.MergePolicy != config.MergeLocal || w.MergePolicy != config.MergePR {
			t.Fatalf("merge policies %s, %s", a.MergePolicy, w.MergePolicy)
		}
		if !a.LocalSquash || !a.LocalPush || w.LocalSquash || w.LocalPush {
			t.Fatalf("local_squash, local_push: api %v %v, web %v %v", a.LocalSquash, a.LocalPush, w.LocalSquash, w.LocalPush)
		}
		if f, err := a.ForRepo("api"); err != nil || !f.LocalSquash || !f.LocalPush {
			t.Fatalf("ForRepo(api) local_squash, local_push = %v %v, %v", f.LocalSquash, f.LocalPush, err)
		}
		for _, c := range []config.Config{a, w} {
			if c.Project != "shop" || c.MaxWorkers != 4 || c.AdhocWeight != 2 || c.StallAfter != 2*time.Hour || c.Data != p.Data || !c.MultiRepo() ||
				!slices.Equal(c.Mgmt.Command, []string{"claude"}) {
				t.Fatalf("whole-project settings of %s: %+v", c.Repo, c)
			}
		}
		if got, err := w.ForRepo(""); err != nil || got.Root != api {
			t.Fatalf("web's ForRepo(\"\") = %s, %v", got.Root, err)
		}
		if got, err := a.ForRepo("web"); err != nil || got.Root != web {
			t.Fatalf("api's ForRepo(web) = %s, %v", got.Root, err)
		}
		if r, ok := p.Checkout(link); !ok || r.Name != "web" {
			t.Fatalf("Checkout(link) = %v, %v", r.Name, ok)
		}
	}
	p, err := config.LoadProject(api)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p.Data, filepath.Join("rotor", "projects", "shop")) {
		t.Fatalf("data = %s", p.Data)
	}
	want := []config.Ignored{
		{Repo: "api", Key: "project", Path: filepath.Join(api, config.FileName)},
		{Repo: "api", Key: "max_workers", Path: filepath.Join(api, config.FileName)},
		{Repo: "web", Key: "mgmt", Path: filepath.Join(web, config.FileName)},
	}
	if got := p.Ignored(); !slices.Equal(got, want) {
		t.Fatalf("Ignored = %+v, want %+v", got, want)
	}
}

func TestLoadProjectPaths(t *testing.T) {
	projects := projectHome(t)
	dir := filepath.Join(projects, "infra")
	testutil.Mkdir(t, dir, "modules")
	h := t.TempDir()
	t.Setenv("HOME", h)
	testutil.Mkdir(t, h, "live")
	testutil.WriteFile(t, dir, config.ProjectFileName, "[[repo]]\nname = \"modules\"\npath = \"modules\"\n[[repo]]\nname = \"live\"\npath = \"~/live\"\n")
	p, err := config.LoadProject(filepath.Join(h, "live"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Repos[0].Config.Root != filepath.Join(dir, "modules") || p.Repos[1].Config.Root != filepath.Join(h, "live") {
		t.Fatalf("roots %s, %s", p.Repos[0].Config.Root, p.Repos[1].Config.Root)
	}
	if p.MaxWorkers != 3 || !slices.Equal(p.Planner.Command, []string{"claude"}) || p.Repos[1].Config.Path != "" {
		t.Fatalf("defaults: %+v", p)
	}
}

func TestLoadProjectEnvWins(t *testing.T) {
	projects, api, _ := twoRepos(t)
	other := t.TempDir()
	testutil.WriteFile(t, filepath.Join(projects, "solo"), config.ProjectFileName, "[[repo]]\nname = \"x\"\npath = \""+other+"\"\n")
	t.Setenv("ROTOR_PROJECT", "solo")
	p, err := config.LoadProject(api)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "solo" || p.Primary().Config.Root != other {
		t.Fatalf("project = %s, %v", p.Name, p.Names())
	}

	// $ROTOR_PROJECT without a project.toml: the checkout alone, its data under that name.
	t.Setenv("ROTOR_PROJECT", "api-two")
	if p, err = config.LoadProject(api); err != nil {
		t.Fatal(err)
	}
	if p.Path != "" || p.Name != "api" || !strings.HasSuffix(p.Data, "api-two") || p.MaxWorkers != 9 {
		t.Fatalf("project = %+v", p)
	}
}

func TestLoadProjectInTwoProjects(t *testing.T) {
	projects, api, _ := twoRepos(t)
	testutil.WriteFile(t, filepath.Join(projects, "other"), config.ProjectFileName, "[[repo]]\nname = \"api\"\npath = \""+api+"\"\n")
	_, err := config.LoadProject(api)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(projects, "shop")) || !strings.Contains(err.Error(), filepath.Join(projects, "other")) {
		t.Fatalf("err = %v, want both projects named", err)
	}
}

func TestLoadProjectErrors(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"no repos":       {"max_workers = 2\n", "no [[repo]]"},
		"bad name":       {"[[repo]]\nname = \"Web App\"\npath = \"r\"\n", "name \"Web App\""},
		"duplicate name": {"[[repo]]\nname = \"r\"\npath = \"r\"\n[[repo]]\nname = \"r\"\npath = \"r\"\n", "listed twice"},
		"missing path":   {"[[repo]]\nname = \"r\"\npath = \"nope\"\n", "is not a directory"},
		"unknown key":    {"verify = [\"x\"]\n[[repo]]\nname = \"r\"\npath = \"r\"\n", "unknown keys: verify"},
		"zero workers":   {"max_workers = 0\n[[repo]]\nname = \"r\"\npath = \"r\"\n", "max_workers 0"},
	} {
		t.Run(name, func(t *testing.T) {
			projects := projectHome(t)
			dir := filepath.Join(projects, "p")
			testutil.Mkdir(t, dir, "r")
			testutil.WriteFile(t, dir, config.ProjectFileName, tc.body)
			t.Setenv("ROTOR_PROJECT", "p")
			_, err := config.LoadProject(filepath.Join(dir, "r"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
