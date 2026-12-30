package doctor_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/testutil"
)

type fakeCore struct {
	hello     hc.Hello
	helloErr  error
	status    hc.ServerStatus
	statusErr error
	terms     []hc.Terminal
}

func (c fakeCore) CheckCompat(context.Context) (hc.Hello, error) { return c.hello, c.helloErr }
func (c fakeCore) List(_ context.Context, p hc.ListParams) ([]hc.Terminal, error) {
	var out []hc.Terminal
	for _, t := range c.terms {
		if t.HasLabels(p.Labels) && (p.All || t.Live()) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (c fakeCore) ServerStatus(context.Context) (hc.ServerStatus, error) {
	return c.status, c.statusErr
}

// fakeGH answers gh invocations from canned output keyed by their joined args.
type fakeGH map[string]ghReply

type ghReply struct {
	out string
	err error
}

func (g fakeGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	r, ok := g[strings.Join(args, " ")]
	if !ok {
		return nil, errors.New("unexpected gh " + strings.Join(args, " "))
	}
	return []byte(r.out), r.err
}

const rulesPath = "api --hostname github.com repos/{owner}/{repo}/rules/branches/main"

// repoView is gh's call that resolves the repository, and ghView its answer for github.com/o/r.
const (
	repoView = "repo view --json url"
	ghView   = `{"url":"https://github.com/o/r"}`
)

// Canned replies of GET repos/{owner}/{repo}/rules/branches/main.
const (
	rulesWithChecks = `[
  {"type": "deletion", "ruleset_source_type": "Repository", "ruleset_id": 1},
  {"type": "required_status_checks", "ruleset_source_type": "Repository", "ruleset_id": 1,
   "parameters": {"strict_required_status_checks_policy": true, "do_not_enforce_on_create": false,
     "required_status_checks": [{"context": "lint", "integration_id": 15368}, {"context": "test"}]}}
]`
	// rulesLoose requires checks but not that branches be up to date.
	rulesLoose = `[
  {"type": "required_status_checks", "ruleset_source_type": "Repository", "ruleset_id": 1,
   "parameters": {"strict_required_status_checks_policy": false, "do_not_enforce_on_create": false,
     "required_status_checks": [{"context": "lint", "integration_id": 15368}, {"context": "test"}]}}
]`
	rulesNoChecks = `[
  {"type": "deletion", "ruleset_source_type": "Repository", "ruleset_id": 1},
  {"type": "pull_request", "ruleset_source_type": "Repository", "ruleset_id": 1,
   "parameters": {"required_approving_review_count": 0}}
]`
)

// socket returns the path of a listening unix socket. Socket paths are short-lived and must be
// short, so it lives under the system temp dir rather than t.TempDir.
func socket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "rotor-doctor")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "c.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return path
}

type setup struct {
	remote   bool
	toml     string
	core     fakeCore
	noSocket bool
	headless bool
	gh       fakeGH
	missing  []string
	appJSON  string
	// unmigrated leaves a job in the main checkout's .scratch/.
	unmigrated bool
	// claimedBy is another checkout that has claimed the project's data directory.
	claimedBy string
	// noPlanner leaves the project without a live planner terminal.
	noPlanner bool
	// recipes are the justfile's recipes; nil means just can't list any.
	recipes []string
	// stale is the stale worktrees finder; nil skips the check.
	stale doctor.StaleFinder

	// releases answers the version checks' lookups; nil is currentReleases (every tool current).
	releases doctor.Releases
	// version is rotor's version ("0.5.0" when empty); exe the running rotor's path.
	version, exe string
	// appVersion is what herdr-app --version prints ("herdr-app 0.1.18" when empty).
	appVersion string
	// exec answers the commands doctor runs, by joined argv, over defaultExec.
	exec map[string]string
	// resolved maps a binary's path to its symlink-resolved one (identity otherwise).
	resolved map[string]string
	// env is GOBIN, GOPATH and HOME.
	env map[string]string
}

// versionedApp is the fake app with herdr-app --version.
type versionedApp struct {
	*apptest.Fake
	version string
}

func (a versionedApp) Version(context.Context) (string, error) { return a.version, nil }

// fakeReleases answers lookups by source key and counts them; a missing key is a failed lookup.
type fakeReleases struct {
	mu      sync.Mutex
	answers map[string]doctor.Release
	asked   []string
	err     error
}

func (f *fakeReleases) Latest(_ context.Context, s doctor.Source) (doctor.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, s.Key())
	if f.err != nil {
		return doctor.Release{}, f.err
	}
	r, ok := f.answers[s.Key()]
	if !ok {
		return doctor.Release{}, errors.New("no release for " + s.Key())
	}
	return r, nil
}

// currentReleases says every default tool is current.
func currentReleases() *fakeReleases {
	return &fakeReleases{answers: map[string]doctor.Release{
		"github:github.com/Charg/rotor":        {Version: "v0.5.0"},
		"github:github.com/cli/cli":            {Version: "v2.106.1"},
		"herdr:core":                           {Version: "0.1.22"},
		"herdr:app":                            {Version: "0.1.18", CoreMin: "0.1.20"},
		"npm:@anthropic-ai/claude-code@latest": {Version: "2.1.332"},
		"npm:@anthropic-ai/claude-code@stable": {Version: "2.1.330"},
	}}
}

// behindReleases says every default tool is behind.
func behindReleases() *fakeReleases {
	return &fakeReleases{answers: map[string]doctor.Release{
		"github:github.com/Charg/rotor":        {Version: "v0.6.0"},
		"github:github.com/cli/cli":            {Version: "v2.108.0"},
		"herdr:core":                           {Version: "0.1.23"},
		"herdr:app":                            {Version: "0.1.21", CoreMin: "0.1.20"},
		"npm:@anthropic-ai/claude-code@latest": {Version: "2.1.350"},
		"npm:@anthropic-ai/claude-code@stable": {Version: "2.1.345"},
	}}
}

var defaultExec = map[string]string{
	"gh --version":              "gh version 2.106.1 (2026-12-03)\nhttps://github.com/cli/cli/releases/tag/v2.106.1\n",
	"git --version":             "git version 2.54.0\n",
	"/usr/bin/claude --version": "2.1.332 (Claude Code)\n",
	"/usr/bin/claude doctor":    "Claude Code doctor\n\nAuto-updates: enabled\nAuto-update channel: latest\n",
}

func run(t *testing.T, s setup) []doctor.Result {
	t.Helper()
	return runPrepared(t, s, nil)
}

// runPrepared is run, calling prepare (when set) with the repo's loaded config before doctor runs.
func runPrepared(t *testing.T, s setup, prepare func(config.Config)) []doctor.Result {
	t.Helper()
	repo := testutil.GitRepo(t)
	if s.remote {
		testutil.Git(t, repo, "remote", "add", "origin", "https://example.invalid/o/r.git")
		testutil.Git(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
		testutil.Git(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	}
	if s.toml != "" {
		testutil.WriteFile(t, repo, "rotor.toml", s.toml)
	}
	cfg := config.Default(repo) // an invalid rotor.toml is doctor's to report; the data directory is the default project's
	if prepare != nil {
		loaded, err := config.Load(repo)
		if err != nil {
			t.Fatal(err)
		}
		prepare(loaded)
	}
	if s.appJSON != "" {
		testutil.WriteFile(t, cfg.Data, "state/app.json", s.appJSON)
	}
	if s.unmigrated {
		testutil.WriteFile(t, repo, filepath.Join(home.LegacyJobs, "x-00001", "spec.md"), "---\nstatus: ready\n---\n# X\n")
	}
	if s.claimedBy != "" {
		if err := home.Claim(cfg.Data, s.claimedBy); err != nil {
			t.Fatal(err)
		}
	}
	sock := filepath.Join(t.TempDir(), "missing.sock")
	if !s.noSocket {
		sock = socket(t)
	}
	a := apptest.New()
	a.SetUnavailable(s.headless)
	if s.releases == nil {
		s.releases = currentReleases()
	}
	if s.version == "" {
		s.version = "0.5.0"
	}
	if s.exe == "" {
		s.exe = "/usr/local/bin/rotor"
	}
	if s.appVersion == "" {
		s.appVersion = "herdr-app 0.1.18"
	}
	if s.core.hello.Version == "" && s.core.helloErr == nil {
		s.core.hello.Version = "0.1.22"
	}
	if !s.noPlanner {
		s.core.terms = append(s.core.terms, hc.Terminal{Address: "t9", State: hc.StateLive,
			Labels: map[string]string{hc.LabelProject: config.Default(repo).Project, hc.LabelRole: hc.RolePlanner}})
	}
	d := &doctor.Doctor{
		Dir:        testutil.Mkdir(t, repo, "sub"),
		Socket:     func() (string, error) { return sock, nil },
		Core:       func(string) doctor.Core { return s.core },
		App:        versionedApp{Fake: a, version: s.appVersion},
		GH:         s.gh,
		Releases:   s.releases,
		Version:    s.version,
		Executable: func() (string, error) { return s.exe, nil },
		Exec: func(_ context.Context, _ string, argv ...string) (string, error) {
			k := strings.Join(argv, " ")
			if out, ok := s.exec[k]; ok {
				return out, nil
			}
			if out, ok := defaultExec[k]; ok {
				return out, nil
			}
			return "", errors.New("unexpected command " + k)
		},
		EvalSymlinks: func(p string) (string, error) {
			if r, ok := s.resolved[p]; ok {
				return r, nil
			}
			return p, nil
		},
		Getenv: func(k string) string { return s.env[k] },
		LookPath: func(p string) (string, error) {
			if slices.Contains(s.missing, p) {
				return "", errors.New("not found")
			}
			return "/usr/bin/" + p, nil
		},
		Recipes: func(context.Context, string, bool) ([]string, error) {
			if s.recipes == nil {
				return nil, errors.New("no justfile found")
			}
			return s.recipes, nil
		},
		Stale: s.stale,
	}
	rs := d.Run(t.Context())
	var out bytes.Buffer
	doctor.Print(&out, rs)
	t.Log("\n" + out.String())
	return rs
}

func level(t *testing.T, rs []doctor.Result, name string) doctor.Level {
	t.Helper()
	for _, r := range rs {
		if r.Name == name {
			return r.Level
		}
	}
	t.Fatalf("no %q check in %+v", name, rs)
	return 0
}

var ghOK = fakeGH{repoView: {out: ghView}}

func TestDoctor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  setup
		want   map[string]doctor.Level
		failed bool
	}{
		{
			name:  "healthy, pr",
			setup: setup{remote: true, toml: "merge_policy = \"pr\"\nverify = [\"just lint\"]", gh: ghOK, recipes: []string{"lint"}},
			want: map[string]doctor.Level{
				"core socket": doctor.Pass, "core version": doctor.Pass, "herdr app": doctor.Pass,
				"main checkout": doctor.Pass, "config": doctor.Pass, "git remote": doctor.Pass,
				"default branch": doctor.Pass, "gh": doctor.Pass, "merge policy": doctor.Pass,
				"worker command": doctor.Pass, "grader command": doctor.Pass, "mgmt command": doctor.Pass,
				"planner command": doctor.Pass, "planner terminal": doctor.Pass, "verify": doctor.Pass,
				"director command": doctor.Pass, "setup": doctor.Pass, "teardown": doctor.Pass,
				"ship build": doctor.Pass, "ship deliver": doctor.Pass,
				"preview build": doctor.Pass, "preview deliver": doctor.Pass, "preview teardown": doctor.Pass,
				"rotor version": doctor.Pass, "gh version": doctor.Pass, "agent CLI claude": doctor.Pass,
			},
		},
		{
			name:  "setup and teardown recipes exist",
			setup: setup{remote: true, gh: ghOK, toml: "setup = [\"just worktree-setup\"]\nteardown = [\"just worktree-teardown\"]", recipes: []string{"worktree-setup", "worktree-teardown"}},
			want:  map[string]doctor.Level{"setup": doctor.Pass, "teardown": doctor.Pass},
		},
		{
			name:  "ship commands resolve",
			setup: setup{remote: true, gh: ghOK, toml: "[ship]\nbuild = [\"just apk\"]\ndeliver = [\"tailscale file cp x phone:\"]", recipes: []string{"apk"}},
			want:  map[string]doctor.Level{"ship build": doctor.Pass, "ship deliver": doctor.Pass, "ship worktree": doctor.Pass, "ship artifacts": doctor.Pass},
		},
		{
			name:   "ship build recipe missing",
			setup:  setup{remote: true, gh: ghOK, toml: "[ship]\nbuild = [\"just apk\"]", recipes: []string{"lint"}},
			want:   map[string]doctor.Level{"ship build": doctor.Fail, "ship deliver": doctor.Pass},
			failed: true,
		},
		{
			name:   "ship deliver program missing",
			setup:  setup{remote: true, gh: ghOK, toml: "[ship]\nbuild = [\"make apk\"]\ndeliver = [\"tailscale file cp x phone:\"]", missing: []string{"tailscale"}},
			want:   map[string]doctor.Level{"ship build": doctor.Pass, "ship deliver": doctor.Fail},
			failed: true,
		},
		{
			name:  "preview commands resolve",
			setup: setup{remote: true, gh: ghOK, toml: "[preview]\nbuild = [\"just apk-preview\"]\ndeliver = [\"tailscale file cp x phone:\"]\nteardown = [\"adb uninstall x\"]", recipes: []string{"apk-preview"}},
			want:  map[string]doctor.Level{"preview build": doctor.Pass, "preview deliver": doctor.Pass, "preview teardown": doctor.Pass},
		},
		{
			name:   "preview teardown program missing",
			setup:  setup{remote: true, gh: ghOK, toml: "[preview]\nbuild = [\"just apk-preview\"]\nteardown = [\"adb uninstall x\"]", recipes: []string{"apk-preview"}, missing: []string{"adb"}},
			want:   map[string]doctor.Level{"preview build": doctor.Pass, "preview deliver": doctor.Pass, "preview teardown": doctor.Fail},
			failed: true,
		},
		{
			name:   "preview build recipe missing",
			setup:  setup{remote: true, gh: ghOK, toml: "[preview]\nbuild = [\"just apk-preview\"]", recipes: []string{"lint"}},
			want:   map[string]doctor.Level{"preview build": doctor.Fail, "preview teardown": doctor.Pass},
			failed: true,
		},
		{
			name:   "setup recipe missing",
			setup:  setup{remote: true, gh: ghOK, toml: `setup = ["just worktree-setup"]`, recipes: []string{"lint"}},
			want:   map[string]doctor.Level{"setup": doctor.Fail, "teardown": doctor.Pass},
			failed: true,
		},
		{
			name:   "teardown program missing",
			setup:  setup{remote: true, gh: ghOK, toml: `teardown = ["docker compose down"]`, missing: []string{"docker"}},
			want:   map[string]doctor.Level{"setup": doctor.Pass, "teardown": doctor.Fail},
			failed: true,
		},
		{
			name:  "empty verify only warns",
			setup: setup{remote: true, gh: ghOK},
			want:  map[string]doctor.Level{"verify": doctor.Warn},
		},
		{
			name:  "default grader matches the worker: only a warning",
			setup: setup{remote: true, toml: "verify = [\"just lint\"]", gh: ghOK, recipes: []string{"lint"}},
			want:  map[string]doctor.Level{"grader independence": doctor.Warn},
		},
		{
			name:  "a different grader passes independence",
			setup: setup{remote: true, toml: "[grader]\ncommand = [\"codex\"]", gh: ghOK},
			want:  map[string]doctor.Level{"grader independence": doctor.Pass, "grader command": doctor.Pass},
		},
		{
			name:  "verify recipe exists",
			setup: setup{remote: true, gh: ghOK, toml: `verify = ["just lint"]`, recipes: []string{"lint", "test"}},
			want:  map[string]doctor.Level{"verify": doctor.Pass},
		},
		{
			name:   "verify recipe missing",
			setup:  setup{remote: true, gh: ghOK, toml: `verify = ["just lint"]`, recipes: []string{"test"}},
			want:   map[string]doctor.Level{"verify": doctor.Fail},
			failed: true,
		},
		{
			name:   "verify with no justfile",
			setup:  setup{remote: true, gh: ghOK, toml: `verify = ["just lint"]`},
			want:   map[string]doctor.Level{"verify": doctor.Fail},
			failed: true,
		},
		{
			name: "verify through nix develop",
			setup: setup{remote: true, gh: ghOK, toml: `verify = ["nix develop -c just lint"]`,
				recipes: []string{"lint"}, missing: []string{"just"}},
			want: map[string]doctor.Level{"verify": doctor.Pass},
		},
		{
			name:   "verify program missing",
			setup:  setup{remote: true, gh: ghOK, toml: `verify = ["missingprog x"]`, missing: []string{"missingprog"}},
			want:   map[string]doctor.Level{"verify": doctor.Fail},
			failed: true,
		},
		{
			name:  "no planner terminal only warns",
			setup: setup{remote: true, toml: `merge_policy = "pr"`, gh: ghOK, noPlanner: true},
			want:  map[string]doctor.Level{"planner terminal": doctor.Warn, "planner command": doctor.Pass},
		},
		{
			name: "a finished planner only warns",
			setup: setup{remote: true, gh: ghOK, noPlanner: true, core: fakeCore{terms: []hc.Terminal{{Address: "t9", State: hc.StateFinished,
				Labels: map[string]string{hc.LabelRole: hc.RolePlanner}}}}},
			want: map[string]doctor.Level{"planner terminal": doctor.Warn},
		},
		{
			name:  "headless app and no rotor.toml only warn",
			setup: setup{remote: true, headless: true, gh: ghOK},
			want: map[string]doctor.Level{"herdr app": doctor.Warn, "config": doctor.Warn, "merge policy": doctor.Pass,
				"rotor version": doctor.Pass, "gh version": doctor.Pass, "agent CLI claude": doctor.Pass},
		},
		{
			name:  "space recorded but closed",
			setup: setup{remote: true, gh: ghOK, appJSON: `{"space_id": "sp9"}`},
			want:  map[string]doctor.Level{"herdr app": doctor.Pass, "project space": doctor.Warn},
		},
		{
			name:   "no core socket",
			setup:  setup{noSocket: true},
			want:   map[string]doctor.Level{"core socket": doctor.Fail, "rotor version": doctor.Pass, "gh version": doctor.Pass},
			failed: true,
		},
		{
			name:   "incompatible core",
			setup:  setup{core: fakeCore{helloErr: &hc.CompatError{Version: "0.1.2", Missing: []string{"events.subscribe"}}}},
			want:   map[string]doctor.Level{"core version": doctor.Fail},
			failed: true,
		},
		{
			name:  "core older than tested",
			setup: setup{core: fakeCore{hello: hc.Hello{Version: "0.1.18"}}},
			want:  map[string]doctor.Level{"core version": doctor.Warn, "herdr app": doctor.Pass},
		},
		{
			name:   "core not answering",
			setup:  setup{core: fakeCore{helloErr: errors.New("connection refused")}},
			want:   map[string]doctor.Level{"core hello": doctor.Fail},
			failed: true,
		},
		{
			name:  "no remote with pr falls back to local",
			setup: setup{toml: `merge_policy = "pr"`},
			want:  map[string]doctor.Level{"git remote": doctor.Warn, "default branch": doctor.Pass, "merge policy": doctor.Warn},
		},
		{
			name:  "no remote with local",
			setup: setup{toml: `merge_policy = "local"`},
			want:  map[string]doctor.Level{"merge policy": doctor.Pass},
		},
		{
			name:  "local squash and push with a remote",
			setup: setup{remote: true, gh: ghOK, toml: "merge_policy = \"local\"\nlocal_squash = true\nlocal_push = true"},
			want:  map[string]doctor.Level{"merge policy": doctor.Pass, "local squash": doctor.Pass, "local push": doctor.Pass},
		},
		{
			name:   "local push without a remote",
			setup:  setup{toml: "merge_policy = \"local\"\nlocal_push = true"},
			want:   map[string]doctor.Level{"merge policy": doctor.Pass, "local push": doctor.Fail},
			failed: true,
		},
		{
			name:  "local squash without a remote passes",
			setup: setup{toml: "merge_policy = \"local\"\nlocal_squash = true"},
			want:  map[string]doctor.Level{"local squash": doctor.Pass},
		},
		{
			name:  "local keys under pr are ignored",
			setup: setup{remote: true, gh: ghOK, toml: "merge_policy = \"pr\"\nlocal_squash = true\nlocal_push = true"},
			want:  map[string]doctor.Level{"merge policy": doctor.Pass, "local merge": doctor.Warn},
		},
		{
			name:   "local accept auto without a remote",
			setup:  setup{toml: "merge_policy = \"local\"\nlocal_push = true\nlocal_accept = \"auto\""},
			want:   map[string]doctor.Level{"local push": doctor.Fail, "local accept": doctor.Fail},
			failed: true,
		},
		{
			name:  "local accept auto with a remote",
			setup: setup{remote: true, gh: ghOK, toml: "merge_policy = \"local\"\nlocal_push = true\nlocal_accept = \"auto\""},
			want:  map[string]doctor.Level{"merge policy": doctor.Pass, "local push": doctor.Pass},
		},
		{
			name: "local squash with an old git",
			setup: setup{toml: "merge_policy = \"local\"\nlocal_squash = true",
				exec: map[string]string{"git --version": "git version 2.37.1\n"}},
			want:   map[string]doctor.Level{"local squash": doctor.Fail},
			failed: true,
		},
		{
			name:   "gh not logged in",
			setup:  setup{remote: true, gh: fakeGH{repoView: {err: errors.New("gh repo view: To get started with GitHub CLI, please run:  gh auth login")}, "auth status --hostname example.invalid": {err: errors.New("gh auth status: You are not logged into any GitHub hosts")}}},
			want:   map[string]doctor.Level{"gh": doctor.Fail},
			failed: true,
		},
		{
			name:  "auto with required checks",
			setup: setup{remote: true, toml: `merge_policy = "auto"`, gh: fakeGH{repoView: {out: ghView}, rulesPath: {out: rulesWithChecks}}},
			want:  map[string]doctor.Level{"merge policy": doctor.Pass},
		},
		{
			name:  "auto with loose required checks",
			setup: setup{remote: true, toml: `merge_policy = "auto"`, gh: fakeGH{repoView: {out: ghView}, rulesPath: {out: rulesLoose}}},
			want:  map[string]doctor.Level{"merge policy": doctor.Warn},
		},
		{
			name:   "auto without required checks",
			setup:  setup{remote: true, toml: `merge_policy = "auto"`, gh: fakeGH{repoView: {out: ghView}, rulesPath: {out: rulesNoChecks}}},
			want:   map[string]doctor.Level{"merge policy": doctor.Fail},
			failed: true,
		},
		{
			name:   "auto with no rules at all",
			setup:  setup{remote: true, toml: `merge_policy = "auto"`, gh: fakeGH{repoView: {out: ghView}, rulesPath: {out: "[]"}}},
			want:   map[string]doctor.Level{"merge policy": doctor.Fail},
			failed: true,
		},
		{
			name:   "auto when the rules can't be read",
			setup:  setup{remote: true, toml: `merge_policy = "auto"`, gh: fakeGH{repoView: {out: ghView}, rulesPath: {err: errors.New("HTTP 404")}}},
			want:   map[string]doctor.Level{"merge policy": doctor.Fail},
			failed: true,
		},
		{
			name: "auto without gh",
			setup: setup{remote: true, toml: `merge_policy = "auto"`,
				gh: fakeGH{repoView: {err: errors.New("not logged in")}}},
			want:   map[string]doctor.Level{"gh": doctor.Fail, "merge policy": doctor.Fail},
			failed: true,
		},
		{
			name:   "grader command missing",
			setup:  setup{remote: true, gh: ghOK, toml: "[grader]\ncommand = [\"codex\"]", missing: []string{"codex"}},
			want:   map[string]doctor.Level{"worker command": doctor.Pass, "grader command": doctor.Fail},
			failed: true,
		},
		{
			name:   "director command missing",
			setup:  setup{remote: true, gh: ghOK, toml: "[director]\ncommand = [\"codex\"]", missing: []string{"codex"}},
			want:   map[string]doctor.Level{"planner command": doctor.Pass, "director command": doctor.Fail},
			failed: true,
		},
		{
			name:   "invalid rotor.toml",
			setup:  setup{toml: `merge_policy = "sometimes"`},
			want:   map[string]doctor.Level{"config": doctor.Fail, "rotor version": doctor.Pass, "core version": doctor.Pass},
			failed: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rs := run(t, tc.setup)
			for name, want := range tc.want {
				if got := level(t, rs, name); got != want {
					t.Errorf("%s = %s, want %s", name, got, want)
				}
			}
			if got := doctor.Failed(rs); got != tc.failed {
				t.Errorf("Failed = %v, want %v", got, tc.failed)
			}
			for _, r := range rs {
				if r.Level != doctor.Pass && r.Fix == "" {
					t.Errorf("%s is %s without a fix", r.Name, r.Level)
				}
			}
		})
	}
}

// A passing local push says when auto-accept is on, and only then.
func TestDoctorLocalAcceptDetail(t *testing.T) {
	for toml, want := range map[string]bool{
		"merge_policy = \"local\"\nlocal_push = true\nlocal_accept = \"auto\"": true,
		"merge_policy = \"local\"\nlocal_push = true":                          false,
	} {
		rs := run(t, setup{remote: true, gh: ghOK, toml: toml})
		for _, r := range rs {
			if r.Name == "local accept" {
				t.Errorf("%q: unexpected %+v", toml, r)
			}
			if r.Name == "local push" && strings.Contains(r.Detail, "auto-accept") != want {
				t.Errorf("%q: local push detail %q, want auto-accept mentioned = %v", toml, r.Detail, want)
			}
		}
	}
}

func TestDoctorOutsideRepo(t *testing.T) {
	d := &doctor.Doctor{
		Dir:    t.TempDir(),
		Socket: func() (string, error) { return "", errors.New("no runtime dir") },
		App:    apptest.New(),
	}
	rs := d.Run(t.Context())
	if level(t, rs, "git") != doctor.Fail || level(t, rs, "core socket") != doctor.Fail || !doctor.Failed(rs) {
		t.Errorf("results = %+v", rs)
	}
}

func TestRequiredChecks(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{rulesWithChecks, []string{"lint", "test"}},
		{rulesNoChecks, nil},
		{"[]", nil},
	} {
		got, err := doctor.RequiredChecks([]byte(tc.in))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("RequiredChecks(%.40q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	if _, err := doctor.RequiredChecks([]byte(`{"message": "Not Found"}`)); err == nil {
		t.Error("want an error for a non-array reply")
	}
}

func TestCheckVerify(t *testing.T) {
	look := func(p string) (string, error) {
		if p == "just" || p == "go" || p == "nix" {
			return "/usr/bin/" + p, nil
		}
		return "", errors.New("not found")
	}
	var calls []bool
	recipes := func(_ context.Context, _ string, nix bool) ([]string, error) {
		calls = append(calls, nix)
		if nix {
			return []string{"lint", "test"}, nil
		}
		return []string{"lint"}, nil
	}
	for _, tc := range []struct {
		verify []string
		want   doctor.Level
		detail string
	}{
		{nil, doctor.Warn, "none configured"},
		{[]string{"just lint", "go test ./..."}, doctor.Pass, "just lint, go test ./..."},
		{[]string{"just lint", "just test"}, doctor.Fail, `"just test": the justfile has no test recipe`},
		{[]string{"nix develop --command just test"}, doctor.Pass, ""},
		{[]string{"nix develop -c anything"}, doctor.Pass, ""},
		{[]string{"CGO_ENABLED=0 go vet ./..."}, doctor.Pass, ""},
		{[]string{"cd sub && just lint"}, doctor.Pass, ""},
		{[]string{"make lint"}, doctor.Fail, `"make lint": make not found on PATH`},
	} {
		calls = nil
		r := doctor.CheckVerify(t.Context(), "/repo", tc.verify, look, recipes)
		if r.Name != "verify" || r.Level != tc.want || !strings.Contains(r.Detail, tc.detail) {
			t.Errorf("CheckVerify(%q) = %+v, want %s containing %q", tc.verify, r, tc.want, tc.detail)
		}
		if r.Level != doctor.Pass && r.Fix == "" {
			t.Errorf("CheckVerify(%q) has no fix", tc.verify)
		}
		if len(calls) > 1 && calls[0] == calls[1] {
			t.Errorf("CheckVerify(%q) listed recipes twice: %v", tc.verify, calls)
		}
	}
}

func TestCheckSetupTeardown(t *testing.T) {
	look := func(p string) (string, error) {
		if p == "just" || p == "npm" {
			return "/usr/bin/" + p, nil
		}
		return "", errors.New("not found")
	}
	recipes := func(context.Context, string, bool) ([]string, error) { return []string{"worktree-setup"}, nil }
	for _, check := range []struct {
		name string
		fn   func(context.Context, string, []string, func(string) (string, error), doctor.RecipeLister) doctor.Result
	}{{"setup", doctor.CheckSetup}, {"teardown", doctor.CheckTeardown}, {"ship build", doctor.CheckShipBuild}, {"ship deliver", doctor.CheckShipDeliver}, {"preview build", doctor.CheckPreviewBuild}, {"preview deliver", doctor.CheckPreviewDeliver}, {"preview teardown", doctor.CheckPreviewTeardown}} {
		for _, tc := range []struct {
			cmds   []string
			want   doctor.Level
			detail string
		}{
			{nil, doctor.Pass, "none configured"},
			{[]string{"just worktree-setup", "npm ci"}, doctor.Pass, "just worktree-setup, npm ci"},
			{[]string{"just worktree-teardown"}, doctor.Fail, `"just worktree-teardown": the justfile has no worktree-teardown recipe`},
			{[]string{"docker compose down"}, doctor.Fail, `"docker compose down": docker not found on PATH`},
		} {
			r := check.fn(t.Context(), "/repo", tc.cmds, look, recipes)
			if r.Name != check.name || r.Level != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("Check %s(%q) = %+v, want %s containing %q", check.name, tc.cmds, r, tc.want, tc.detail)
			}
			if r.Level == doctor.Fail && !strings.Contains(r.Fix, "change "+check.name+" in rotor.toml") {
				t.Errorf("Check %s(%q) fix = %q", check.name, tc.cmds, r.Fix)
			}
		}
	}
}

func TestCheckGraderIndependence(t *testing.T) {
	for _, tc := range []struct {
		name           string
		worker, grader []string
		want           doctor.Level
		detail         string
	}{
		{"defaults", []string{"claude"}, []string{"claude"}, doctor.Warn, "both run claude:"},
		{"nix develop unwrapped", []string{"nix", "develop", "-c", "claude", "--session-id", "{session}"}, []string{"claude"}, doctor.Warn, "both run claude:"},
		{"nix develop --command, by base name", []string{"claude"}, []string{"FOO=1", "nix", "develop", "--command", "/usr/bin/claude"}, doctor.Warn, "both run claude:"},
		{"different models", []string{"claude", "--model", "sonnet"}, []string{"claude", "--model", "opus"}, doctor.Pass, "claude: worker model sonnet, grader model opus"},
		{"different models, = form", []string{"claude", "--model=sonnet"}, []string{"claude", "--model", "opus"}, doctor.Pass, "claude: worker model sonnet, grader model opus"},
		{"model on one only", []string{"claude"}, []string{"claude", "--model", "opus"}, doctor.Pass, "claude: worker model default, grader model opus"},
		{"different agents", []string{"claude"}, []string{"codex"}, doctor.Pass, "worker claude, grader codex"},
		{"same model, both forms", []string{"claude", "--model", "sonnet"}, []string{"claude", "--model=sonnet"}, doctor.Warn, "both run claude with model sonnet:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := doctor.CheckGraderIndependence(tc.worker, tc.grader)
			if r.Name != "grader independence" || r.Level != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("= %+v, want %s with %q", r, tc.want, tc.detail)
			}
			if r.Level == doctor.Warn && (!strings.Contains(r.Fix, "[grader].command") || !strings.Contains(r.Detail, "isn't the agent that wrote the work")) {
				t.Errorf("warning %+v doesn't explain itself", r)
			}
		})
	}
}

// With the default config, doctor prints the independence warning and its fix, and still doesn't fail.
func TestDoctorPrintsIndependenceWarning(t *testing.T) {
	rs := run(t, setup{remote: true, toml: "verify = [\"just lint\"]", gh: ghOK, recipes: []string{"lint"}})
	var out bytes.Buffer
	doctor.Print(&out, rs)
	if !strings.Contains(out.String(), "grader independence") || !strings.Contains(out.String(), "set a different agent or --model") {
		t.Errorf("doctor output lacks the independence warning and fix:\n%s", out.String())
	}
	if doctor.Failed(rs) {
		t.Errorf("doctor failed on the default config:\n%s", out.String())
	}
}

func TestCheckReview(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Data = root
	found := func(missing ...string) func(string) (string, error) {
		return func(p string) (string, error) {
			if slices.Contains(missing, p) {
				return "", errors.New("not found")
			}
			return "/bin/" + p, nil
		}
	}
	recipes := func(context.Context, string, bool) ([]string, error) { return []string{"review"}, nil }

	r := doctor.CheckReview(t.Context(), root, cfg, found(), recipes)
	if r.Name != "review" || r.Level != doctor.Pass {
		t.Fatalf("= %+v", r)
	}
	for _, want := range []string{"correctness (blocking)", "security (blocking)", "tests (blocking)", "design (blocking)", "performance (advisory)", "judge claude"} {
		if !strings.Contains(r.Detail, want) {
			t.Errorf("detail %q lacks %q", r.Detail, want)
		}
	}

	custom := cfg
	custom.ReviewerConfigs = []config.ReviewerConfig{{Name: "docs", Checks: []string{"Docs match"}, Command: []string{"codex", "exec"}}}
	r = doctor.CheckReview(t.Context(), root, custom, found("codex"), recipes)
	if r.Level != doctor.Fail || !strings.Contains(r.Detail, "codex not found on PATH") || !strings.Contains(r.Fix, "[[reviewer]]") {
		t.Errorf("missing reviewer program = %+v", r)
	}
	custom.ReviewerConfigs = []config.ReviewerConfig{{Name: "security", When: []string{"internal/auth/**", "go.mod"}}}
	if r = doctor.CheckReview(t.Context(), root, custom, found(), recipes); !strings.Contains(r.Detail, "security (blocking, when internal/auth/** go.mod), tests (blocking)") {
		t.Errorf("detail %q lacks security's when globs", r.Detail)
	}
	custom.ReviewerConfigs = nil
	custom.Review.Judge.Command = []string{"nix", "develop", "-c", "just", "judge"}
	if r := doctor.CheckReview(t.Context(), root, custom, found(), recipes); r.Level != doctor.Fail || !strings.Contains(r.Detail, "no judge recipe") {
		t.Errorf("missing judge recipe = %+v", r)
	}

	off := cfg
	off.Review.Enabled = false
	if r := doctor.CheckReview(t.Context(), root, off, found("claude"), recipes); r.Level != doctor.Pass || !strings.Contains(r.Detail, "off") {
		t.Errorf("disabled = %+v", r)
	}
	none := cfg
	no := false
	for _, d := range config.DefaultReviewers {
		none.ReviewerConfigs = append(none.ReviewerConfigs, config.ReviewerConfig{Name: d.Name, Enabled: &no})
	}
	if r := doctor.CheckReview(t.Context(), root, none, found(), recipes); r.Level != doctor.Warn || r.Fix == "" {
		t.Errorf("no reviewer = %+v", r)
	}
}

func TestCheckJudgeIndependence(t *testing.T) {
	r := doctor.CheckJudgeIndependence([]string{"claude", "--model", "opus"}, []string{"claude", "--model=opus"})
	if r.Name != "judge independence" || r.Level != doctor.Warn || !strings.Contains(r.Detail, "worker and judge both run claude with model opus") ||
		!strings.Contains(r.Fix, "[review.judge].command") {
		t.Errorf("same agent and model = %+v", r)
	}
	r = doctor.CheckJudgeIndependence([]string{"claude", "--model", "opus"}, []string{"claude", "--model", "sonnet"})
	if r.Level != doctor.Pass || r.Detail != "claude: worker model opus, judge model sonnet" {
		t.Errorf("different model = %+v", r)
	}
}

// Doctor reports review on the default config, warns about the judge's independence, and leaves
// both out of a project with review off.
func TestDoctorReview(t *testing.T) {
	rs := run(t, setup{remote: true, toml: "verify = [\"just lint\"]", gh: ghOK, recipes: []string{"lint"}})
	if level(t, rs, "review") != doctor.Pass || level(t, rs, "judge independence") != doctor.Warn || doctor.Failed(rs) {
		t.Errorf("default config: %+v", rs)
	}
	rs = run(t, setup{remote: true, toml: "[review]\nenabled = false", gh: ghOK})
	for _, r := range rs {
		if r.Name == "judge independence" {
			t.Errorf("judge independence with review off: %+v", r)
		}
	}
	if level(t, rs, "review") != doctor.Pass {
		t.Errorf("review off: %+v", rs)
	}
}

// Required checks that don't require branches to be up to date are a warning naming the branch,
// whose fix is the ruleset's setting; AutoMergeSafe still accepts them.
func TestDoctorAutoLooseChecks(t *testing.T) {
	rs := run(t, setup{remote: true, toml: `merge_policy = "auto"`, gh: fakeGH{repoView: {out: ghView}, rulesPath: {out: rulesLoose}}})
	i := slices.IndexFunc(rs, func(r doctor.Result) bool { return r.Name == "merge policy" })
	if i < 0 || rs[i].Level != doctor.Warn {
		t.Fatalf("merge policy %+v, want a warning", rs)
	}
	for _, want := range []string{"tested against an old base", "main doesn't require branches to be up to date"} {
		if !strings.Contains(rs[i].Detail, want) {
			t.Errorf("detail %q lacks %q", rs[i].Detail, want)
		}
	}
	if want := "Require branches to be up to date before merging"; !strings.Contains(rs[i].Fix, want) || !strings.Contains(rs[i].Fix, "main") {
		t.Errorf("fix %q, want %q for main", rs[i].Fix, want)
	}
	gh := fakeGH{repoView: {out: ghView}, rulesPath: {out: rulesLoose}}
	if checks, err := doctor.AutoMergeSafe(t.Context(), gh, t.TempDir(), "main"); err != nil || !slices.Equal(checks, []string{"lint", "test"}) {
		t.Errorf("AutoMergeSafe = %v, %v; want the checks", checks, err)
	}
}

// When gh can't work on the repository, the detail and fix name the remote's host.
func TestDoctorGHFailureNamesHost(t *testing.T) {
	rs := run(t, setup{remote: true, gh: fakeGH{
		repoView:                                 {err: errors.New("gh repo view: none of the git remotes point to a known GitHub host")},
		"auth status --hostname example.invalid": {err: errors.New("gh auth status: example.invalid: not logged in")},
	}})
	i := slices.IndexFunc(rs, func(r doctor.Result) bool { return r.Name == "gh" })
	if i < 0 || rs[i].Level != doctor.Fail {
		t.Fatalf("gh check %+v, want a failure", rs)
	}
	if !strings.Contains(rs[i].Detail, "example.invalid: not logged in") {
		t.Errorf("detail %q, want gh auth status for example.invalid", rs[i].Detail)
	}
	if want := "gh auth login --hostname example.invalid"; !strings.Contains(rs[i].Fix, want) {
		t.Errorf("fix %q, want %q", rs[i].Fix, want)
	}
}

// An unmigrated main checkout and a data directory another checkout claimed are failures with
// their fix; doctor itself claims nothing.
func TestDoctorDataDir(t *testing.T) {
	elsewhere := t.TempDir() // another clone, which exists
	for _, tc := range []struct {
		name  string
		setup setup
		want  doctor.Level
		has   []string
	}{
		{"migrated", setup{remote: true, gh: ghOK}, doctor.Pass, []string{"rotor/projects/"}},
		{"unmigrated", setup{remote: true, gh: ghOK, unmigrated: true}, doctor.Fail,
			[]string{home.LegacyJobs + "/", "rotor migrate"}},
		{"claimed", setup{remote: true, gh: ghOK, claimedBy: elsewhere}, doctor.Fail,
			[]string{elsewhere, "$ROTOR_PROJECT"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rs := run(t, tc.setup)
			if got := level(t, rs, "data directory"); got != tc.want {
				t.Errorf("level %v, want %v", got, tc.want)
			}
			var out bytes.Buffer
			doctor.Print(&out, rs)
			for _, w := range tc.has {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output lacks %q:\n%s", w, out.String())
				}
			}
		})
	}
	// Doctor doesn't claim the data directory.
	repo := testutil.GitRepo(t)
	d := &doctor.Doctor{Dir: repo, Socket: func() (string, error) { return "", errors.New("no core") },
		Core: func(string) doctor.Core { return fakeCore{} }, App: apptest.New(), GH: ghOK,
		LookPath: func(p string) (string, error) { return "/usr/bin/" + p, nil }}
	d.Run(t.Context())
	cfg, err := config.Load(repo)
	if err != nil {
		t.Fatal(err)
	}
	if owner, err := home.Owner(cfg.Data); err != nil || owner != "" {
		t.Errorf("doctor claimed the data directory for %q (%v)", owner, err)
	}
}

// TestDoctorMultiRepo: a project with a project.toml gets each repo's checks under its name, and
// a warning for a whole-project key a repo's rotor.toml sets.
func TestDoctorMultiRepo(t *testing.T) {
	api, web := testutil.GitRepo(t), testutil.GitRepo(t)
	testutil.WriteFile(t, web, config.FileName, "max_workers = 9\nverify = [\"npm test\"]\n")
	projects, err := config.ProjectsDir()
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(projects, "shop"), config.ProjectFileName,
		"[[repo]]\nname = \"api\"\npath = \""+api+"\"\n[[repo]]\nname = \"web\"\npath = \""+web+"\"\n")
	d := &doctor.Doctor{
		Dir:      web,
		Socket:   func() (string, error) { return "", errors.New("no core") },
		Core:     func(string) doctor.Core { return fakeCore{} },
		App:      apptest.New(),
		GH:       fakeGH{},
		LookPath: func(p string) (string, error) { return "/usr/bin/" + p, nil },
		Recipes:  func(context.Context, string, bool) ([]string, error) { return nil, errors.New("no justfile") },
	}
	rs := d.Run(t.Context())
	var out bytes.Buffer
	doctor.Print(&out, rs)
	t.Log("\n" + out.String())
	repos := map[string]int{}
	var warned bool
	for _, r := range rs {
		repos[r.Repo]++
		if r.Name == "project" && r.Level == doctor.Warn && strings.Contains(r.Detail, "repo web sets max_workers") {
			warned = true
		}
		if r.Repo != "" && (r.Name == "mgmt command" || r.Name == "planner command") {
			t.Errorf("%s checked per repo", r.Name)
		}
		if strings.HasPrefix(r.Name, "skill ") && r.Repo != "api" {
			t.Errorf("%s checked in repo %q, want only the primary, api", r.Name, r.Repo)
		}
		if r.Name == "skill rotor-mgmt" && r.Level != doctor.Warn {
			t.Errorf("missing mgmt skill = %+v, want a warning", r)
		}
	}
	if repos["api"] == 0 || repos["web"] == 0 {
		t.Fatalf("checks per repo %v, want api's and web's", repos)
	}
	if !strings.Contains(out.String(), "skill rotor-planner") {
		t.Error("no skill checks")
	}
	if !warned {
		t.Fatal("no warning for web's max_workers")
	}
	s := out.String()
	if i, j := strings.Index(s, "\nrepo api\n"), strings.Index(s, "\nrepo web\n"); i < 0 || j < i {
		t.Fatalf("output without repo headings in order:\n%s", s)
	}
}

// Run asks the stale finder once, with doctor's core and the project's config, and reports its
// counts; without a finder there is no check.
func TestDoctorStaleCheck(t *testing.T) {
	var calls int
	var gotCore bool
	finder := func(_ context.Context, cfg config.Config, core doctor.Core) (doctor.Stale, error) {
		calls++
		gotCore = core != nil && cfg.Data != ""
		return doctor.Stale{Counts: []doctor.StaleCount{{Noun: "orphan worktree", N: 1}}}, nil
	}
	rs := run(t, setup{remote: true, gh: ghOK, recipes: []string{"lint", "test"}, stale: finder})
	if calls != 1 || !gotCore || level(t, rs, "stale worktrees") != doctor.Warn {
		t.Errorf("calls %d, core %v, results %+v", calls, gotCore, rs)
	}
	for _, r := range run(t, setup{remote: true, gh: ghOK, recipes: []string{"lint", "test"}}) {
		if r.Name == "stale worktrees" {
			t.Errorf("stale check without a finder: %+v", r)
		}
	}
}
