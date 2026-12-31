package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
)

// Level is a check's outcome.
type Level int

// Levels, in increasing severity.
const (
	Pass Level = iota
	Warn
	Fail
)

func (l Level) String() string {
	switch l {
	case Pass:
		return "ok"
	case Warn:
		return "warn"
	default:
		return "FAIL"
	}
}

// Result is one check's outcome.
type Result struct {
	Name   string
	Level  Level
	Detail string
	// Fix says how to resolve a warning or failure.
	Fix string
	// Repo is the repo a per-repo check of a project of several repos is about, "" for a check of
	// the whole project or of a single-repo project. Print heads each repo's checks with its name.
	Repo string
}

// Core is the part of herdr-core doctor asks. *hc.Client implements it.
type Core interface {
	CheckCompat(ctx context.Context) (hc.Hello, error)
	ServerStatus(ctx context.Context) (hc.ServerStatus, error)
	List(ctx context.Context, p hc.ListParams) ([]hc.Terminal, error)
}

var _ Core = (*hc.Client)(nil)

// GH runs the gh CLI in dir and returns its stdout. A non-zero exit is an error carrying stderr.
type GH interface {
	Run(ctx context.Context, dir string, args ...string) ([]byte, error)
}

// MinTestedCore is the oldest herdr-core version rotor was checked against. Older cores may work
// if CheckCompat passes but get a warning.
const MinTestedCore = "0.1.19"

// Doctor holds the dependencies the checks look at.
type Doctor struct {
	// Dir is where rotor was started; the main checkout is found from it.
	Dir string
	Git gitx.Git
	// Socket resolves the core socket (hc.SocketPath).
	Socket func() (string, error)
	// Core returns a client for the socket at path (hc.New).
	Core func(path string) Core
	App  app.App
	GH   GH
	// LookPath finds a program on PATH (exec.LookPath).
	LookPath func(string) (string, error)
	// Recipes lists the justfile's recipes for the verify check (JustRecipes).
	Recipes RecipeLister
	// Stale finds the project's stale worktrees for the stale worktrees check (CheckStale); nil
	// skips the check.
	Stale StaleFinder
	// ModApp is the herdr app's folder, for the check of the mod installed there (mod.AppDir); nil
	// skips the check.
	ModApp func() (string, error)

	// Releases looks up each tool's latest release for the version checks (a Cache over a
	// Fetcher); nil checks no versions.
	Releases Releases
	// Version is rotor's own version (main.Version).
	Version string
	// Executable is the running rotor's path (os.Executable), for how rotor was installed.
	Executable func() (string, error)
	// Exec runs a tool to read its version (ExecCommand); nil skips gh's and the agent CLI's.
	Exec Exec
	// EvalSymlinks resolves a binary's path (filepath.EvalSymlinks when nil).
	EvalSymlinks func(string) (string, error)
	// Getenv reads GOBIN, GOPATH and HOME (os.Getenv when nil).
	Getenv func(string) string
}

// Run runs every check and returns the results in order.
func (d *Doctor) Run(ctx context.Context) []Result {
	var rs []Result
	add := func(r ...Result) { rs = append(rs, r...) }

	look := d.startLookups(ctx)
	coreRes, core, coreVer := d.core(ctx)
	for i := range coreRes {
		coreRes[i] = d.coreVersion(look, coreRes[i], coreVer)
	}
	add(coreRes...)
	appRes, layout, windowOpen := d.app(ctx)
	add(d.appVersion(ctx, look, appRes, coreVer))
	add(d.rotorVersion(look)...)
	add(d.ghVersion(ctx, look)...)
	if d.ModApp != nil {
		// Without a home directory there is no app folder to look in.
		if dir, err := d.ModApp(); err == nil {
			add(CheckMod(dir))
		}
	}

	root, err := d.Git.MainRoot(ctx, d.Dir)
	if err != nil {
		add(Result{Name: "git", Level: Fail, Detail: err.Error(),
			Fix: "run rotor inside a non-bare git repository (or pass -C <dir>)"})
		return rs
	}
	add(Result{Name: "main checkout", Level: Pass, Detail: root})

	p, err := config.LoadProject(root)
	if err != nil {
		add(Result{Name: "config", Level: Fail, Detail: err.Error(), Fix: "fix " + config.FileName + " (or the project's " + config.ProjectFileName + ")"})
		return rs
	}
	cfg := p.Primary().Config
	if r, ok := p.Checkout(root); ok {
		cfg = r.Config
	}
	if p.Path == "" {
		add(configResult(cfg))
		add(dataDir(cfg))
	} else {
		add(projectResults(p)...)
		add(projectDataDir(p))
	}

	if windowOpen {
		add(space(cfg.Data, layout))
	}
	if core != nil {
		add(planner(ctx, core, cfg))
	}
	var stale Stale
	if d.Stale != nil {
		// One look covers every repo of the project.
		var err error
		stale, err = d.Stale(ctx, cfg, core)
		add(CheckStale(stale, err))
	}
	add(CheckSlots(cfg, stale.OrphanSlots))
	add(CheckGoalShares(cfg))

	// The agent CLIs of every role of every repo, each distinct program once.
	roles := agentRoles(cfg, true)
	if p.Path != "" {
		roles = []agentRole{{"mgmt", cfg.Mgmt.Command}, {"planner", cfg.Planner.Command}, {"director", cfg.DirectorCommand("")}}
		for _, r := range p.Repos {
			roles = append(roles, agentRoles(r.Config, false)...)
		}
	}
	agents := make(chan []Result, 1)
	go func() { agents <- d.agentVersions(ctx, look, cfg.Root, roles) }()

	if p.Path == "" {
		add(d.repoChecks(ctx, cfg, true, agents)...)
		add(CheckSkills(ctx, cfg.Root, GitFiles(d.Git))...)
		return rs
	}
	add(d.command("mgmt", cfg.Mgmt.Command), d.command("planner", cfg.Planner.Command), d.command("director", cfg.DirectorCommand("")))
	add(<-agents...)
	for i, r := range p.Repos {
		repo := append([]Result{{Name: "main checkout", Level: Pass, Detail: r.Config.Root}, configResult(r.Config)}, d.repoChecks(ctx, r.Config, false, nil)...)
		if i == 0 {
			// init installs the skills in the primary repo only.
			repo = append(repo, CheckSkills(ctx, r.Config.Root, GitFiles(d.Git))...)
		}
		for i := range repo {
			repo[i].Repo = r.Name
		}
		add(repo...)
	}
	return rs
}

// configResult reports a repo's rotor.toml.
func configResult(cfg config.Config) Result {
	if cfg.Path == "" {
		return Result{Name: "config", Level: Warn, Detail: config.FileName + " missing, using the defaults",
			Fix: "run `rotor init`"}
	}
	return Result{Name: "config", Level: Pass, Detail: fmt.Sprintf("project %s, merge_policy %s", cfg.Project, cfg.MergePolicy)}
}

// projectResults report a project's project.toml, and warn for each whole-project key a repo's
// rotor.toml sets, which project.toml overrides.
func projectResults(p *config.Project) []Result {
	rs := []Result{{Name: "project", Level: Pass,
		Detail: fmt.Sprintf("%s, repos %s (%s)", p.Name, strings.Join(p.Names(), ", "), p.Path)}}
	for _, ig := range p.Ignored() {
		rs = append(rs, Result{Name: "project", Level: Warn,
			Detail: fmt.Sprintf("repo %s sets %s in %s, which is ignored: %s holds the whole-project settings", ig.Repo, ig.Key, ig.Path, config.ProjectFileName),
			Fix:    fmt.Sprintf("remove %s from %s (set it in %s)", ig.Key, ig.Path, p.Path)})
	}
	return rs
}

// projectDataDir reports the data directory of a project with a project.toml: no repo may still
// hold .scratch/ or .rotor/. Such a project is identified by its repos and claims no directory.
func projectDataDir(p *config.Project) Result {
	const name = "data directory"
	for _, r := range p.Repos {
		if err := home.CheckMigrated(r.Config.Root); err != nil {
			return Result{Name: name, Level: Fail, Detail: err.Error(),
				Fix: "run `rotor migrate` in " + r.Config.Root + " (with no board running and no job in progress)"}
		}
	}
	return Result{Name: name, Level: Pass, Detail: p.Data}
}

// repoChecks are the checks of one repo, cfg: git, gh and its merge policy, its agents' commands
// (mgmt's and the planner's too when roles is set: a single-repo project's), code review, verify,
// setup, teardown and shared touches. The agent CLI results from agents, when not nil, follow the
// command checks.
func (d *Doctor) repoChecks(ctx context.Context, cfg config.Config, roles bool, agents <-chan []Result) []Result {
	var rs []Result
	add := func(r ...Result) { rs = append(rs, r...) }
	root := cfg.Root
	remote, branch, gitRes := d.git(ctx, root)
	add(gitRes...)
	if remote != "" {
		authed := d.gh(ctx, root, remote)
		add(authed)
		add(d.mergePolicy(ctx, root, cfg, branch, authed.Level == Pass))
	} else if cfg.MergePolicy != config.MergeLocal {
		add(Result{Name: "merge policy", Level: Warn,
			Detail: fmt.Sprintf("merge_policy %s without a remote: rotor falls back to local", cfg.MergePolicy),
			Fix:    `add a remote, or set merge_policy = "local"`})
	} else {
		add(Result{Name: "merge policy", Level: Pass, Detail: "local"})
	}
	add(d.localMerge(ctx, cfg, remote)...)

	roleAgents := []struct {
		name string
		config.Agent
	}{{"worker", cfg.Worker}, {"grader", cfg.Grader}}
	if roles {
		roleAgents = append(roleAgents, []struct {
			name string
			config.Agent
		}{{"mgmt", cfg.Mgmt}, {"planner", cfg.Planner}, {"director", config.Agent{Command: cfg.DirectorCommand("")}}}...)
	}
	for _, a := range roleAgents {
		add(d.command(a.name, a.Command))
	}
	if agents != nil {
		add(<-agents...)
	}
	add(CheckGraderIndependence(cfg.Worker.Command, cfg.Grader.Command))
	add(CheckReview(ctx, root, cfg, d.LookPath, d.Recipes))
	if cfg.Review.Enabled {
		add(CheckJudgeIndependence(cfg.Worker.Command, cfg.JudgeCommand()))
	}
	add(CheckVerify(ctx, root, cfg.Verify, d.LookPath, d.Recipes))
	add(CheckSetup(ctx, root, cfg.Setup, d.LookPath, d.Recipes))
	add(CheckTeardown(ctx, root, cfg.Teardown, d.LookPath, d.Recipes))
	add(CheckShipBuild(ctx, root, cfg.Ship.Build, d.LookPath, d.Recipes))
	add(CheckShipDeliver(ctx, root, cfg.Ship.Deliver, d.LookPath, d.Recipes))
	add(d.shipDirs(ctx, cfg)...)
	add(CheckPreviewBuild(ctx, root, cfg.Preview.Build, d.LookPath, d.Recipes))
	add(CheckPreviewDeliver(ctx, root, cfg.Preview.Deliver, d.LookPath, d.Recipes))
	add(CheckPreviewTeardown(ctx, root, cfg.Preview.Teardown, d.LookPath, d.Recipes))
	add(CheckSharedTouches(ctx, root, cfg.SharedTouches, GitFiles(d.Git)))
	return rs
}

// Failed reports whether any result failed.
func Failed(rs []Result) bool {
	for _, r := range rs {
		if r.Level == Fail {
			return true
		}
	}
	return false
}

// dataDir reports the project's data directory. A main checkout still holding .scratch/ or
// .rotor/ fails, as does a data directory another checkout has claimed: every command but migrate
// and doctor refuses them. Doctor claims nothing.
func dataDir(cfg config.Config) Result {
	const name = "data directory"
	if err := home.CheckMigrated(cfg.Root); err != nil {
		return Result{Name: name, Level: Fail, Detail: err.Error(),
			Fix: "run `rotor migrate` (with no board running and no job in progress)"}
	}
	if err := home.Check(cfg.Data, cfg.Root); err != nil {
		return Result{Name: name, Level: Fail, Detail: err.Error(),
			Fix: "set $" + home.ProjectEnv + " (or project in " + config.FileName + ") to another project name for this checkout"}
	}
	return Result{Name: name, Level: Pass, Detail: cfg.Data}
}

// Print writes results as aligned lines, each problem followed by its fix.
func Print(w io.Writer, rs []Result) {
	width := 0
	for _, r := range rs {
		width = max(width, len(r.Name))
	}
	repo := ""
	for _, r := range rs {
		if r.Repo != repo {
			repo = r.Repo
			fmt.Fprintf(w, "\nrepo %s\n", repo)
		}
		fmt.Fprintf(w, "%-4s  %-*s  %s\n", r.Level, width, r.Name, r.Detail)
		if r.Level != Pass && r.Fix != "" {
			fmt.Fprintf(w, "      %-*s  fix: %s\n", width, "", r.Fix)
		}
	}
}

// core checks the core and returns a client for it, or nil when it can't be used, and the core's
// version ("" when it didn't say).
func (d *Doctor) core(ctx context.Context) ([]Result, Core, string) {
	const startHint = "open the herdr app, or start a core with `hc server start`"
	path, err := d.Socket()
	if err != nil {
		return []Result{{Name: "core socket", Level: Fail, Detail: err.Error(), Fix: startHint}}, nil, ""
	}
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return []Result{{Name: "core socket", Level: Fail, Detail: "no socket at " + path, Fix: startHint}}, nil, ""
	case err != nil:
		return []Result{{Name: "core socket", Level: Fail, Detail: err.Error(), Fix: startHint}}, nil, ""
	case fi.Mode()&fs.ModeSocket == 0:
		return []Result{{Name: "core socket", Level: Fail, Detail: path + " is not a socket",
			Fix: "remove it and " + startHint}}, nil, ""
	}
	rs := []Result{{Name: "core socket", Level: Pass, Detail: path}}

	c := d.Core(path)
	hello, err := c.CheckCompat(ctx)
	if ce, ok := errors.AsType[*hc.CompatError](err); ok {
		return append(rs, Result{Name: "core version", Level: Fail, Detail: ce.Error(),
			Fix: "update herdr (herdr-core " + MinTestedCore + " or newer)"}), nil, ""
	}
	if err != nil {
		return append(rs, Result{Name: "core hello", Level: Fail, Detail: err.Error(),
			Fix: "check the core is healthy: `hc server status`; restart it if it hangs"}), nil, ""
	}
	st, err := c.ServerStatus(ctx)
	if err != nil {
		return append(rs, Result{Name: "core status", Level: Fail, Detail: err.Error(),
			Fix: "check the core is healthy: `hc server status`"}), nil, ""
	}
	detail := fmt.Sprintf("herdr-core %s, %d live terminals", hello.Version, st.Live)
	if older(hello.Version, MinTestedCore) {
		return append(rs, Result{Name: "core version", Level: Warn,
			Detail: detail + ", older than the oldest tested (" + MinTestedCore + ")", Fix: "update herdr"}), c, hello.Version
	}
	return append(rs, Result{Name: "core version", Level: Pass, Detail: detail}), c, hello.Version
}

func (d *Doctor) app(ctx context.Context) (Result, app.Layout, bool) {
	l, err := d.App.List(ctx)
	if errors.Is(err, app.ErrUnavailable) {
		return Result{Name: "herdr app", Level: Warn, Detail: "not available, rotor runs headless (no spaces or tabs)",
			Fix: "open the herdr app to see rotor's terminals in a space"}, l, false
	}
	if err != nil {
		return Result{Name: "herdr app", Level: Warn, Detail: err.Error(), Fix: "check `herdr-app status`"}, l, false
	}
	return Result{Name: "herdr app", Level: Pass, Detail: fmt.Sprintf("window open, %d spaces", len(l.Spaces))}, l, true
}

// planner checks the project has a live planner terminal. It only warns: the planner is the human's
// tab, and nothing in rotor depends on it.
func planner(ctx context.Context, core Core, cfg config.Config) Result {
	r := Result{Name: "planner terminal"}
	ts, err := core.List(ctx, hc.ListParams{Labels: map[string]string{hc.LabelProject: cfg.Project, hc.LabelRole: hc.RolePlanner}})
	switch {
	case err != nil:
		r.Level, r.Detail, r.Fix = Warn, err.Error(), "check the core is healthy: `hc server status`"
	case len(ts) == 0:
		r.Level, r.Detail, r.Fix = Warn, "none running: no tab to plan jobs in", "run `rotor init`"
	default:
		r.Level, r.Detail = Pass, ts[0].Address
	}
	return r
}

// space checks the project's space recorded by init is still open.
func space(data string, l app.Layout) Result {
	r := Result{Name: "project space", Level: Warn, Fix: "run `rotor init`"}
	st, err := app.LoadState(data)
	switch {
	case err != nil:
		r.Detail = err.Error()
	case st.SpaceID == "":
		r.Detail = "none yet"
	default:
		s, ok := l.Space(st.SpaceID)
		if !ok {
			r.Detail = st.SpaceID + " is no longer open"
			break
		}
		r.Level, r.Detail, r.Fix = Pass, fmt.Sprintf("%s (%s), %d tabs", s.Name, s.ID, len(s.Tabs)), ""
	}
	return r
}

// git checks the remote and default branch. It returns the remote ("" if none) and the default
// branch.
func (d *Doctor) git(ctx context.Context, root string) (remote, branch string, rs []Result) {
	remote, err := d.Git.Remote(ctx, root)
	if err != nil {
		return "", "", []Result{{Name: "git remote", Level: Fail, Detail: err.Error()}}
	}
	if remote == "" {
		rs = append(rs, Result{Name: "git remote", Level: Warn, Detail: "none: only merge_policy local works",
			Fix: "add one with `git remote add origin <url>` to open PRs"})
	}
	if remote != "" {
		url, _ := d.Git.Run(ctx, root, "remote", "get-url", remote)
		rs = append(rs, Result{Name: "git remote", Level: Pass, Detail: strings.TrimSpace(remote + " " + url)})
	}

	if remote != "" {
		if ref, err := d.Git.Run(ctx, root, "symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
			branch = strings.TrimPrefix(ref, remote+"/")
		}
	}
	if branch == "" {
		ref, err := d.Git.Run(ctx, root, "symbolic-ref", "--short", "HEAD")
		if err != nil {
			rs = append(rs, Result{Name: "default branch", Level: Fail, Detail: "main checkout has a detached HEAD",
				Fix: "check out the default branch in the main checkout"})
			return remote, "", rs
		}
		branch = ref
		if remote != "" {
			rs = append(rs, Result{Name: "default branch", Level: Warn,
				Detail: branch + " (the main checkout's branch; " + remote + "/HEAD is not set)",
				Fix:    "run `git remote set-head " + remote + " --auto`"})
			return remote, branch, rs
		}
	}
	return remote, branch, append(rs, Result{Name: "default branch", Level: Pass, Detail: branch})
}

// gh checks that gh can work on the repository (RepoHost) and names its host. On failure it asks
// gh about the remote URL's host alone, so the detail and the fix name the host that matters: a
// plain `gh auth status` fails for a problem on any host gh knows.
func (d *Doctor) gh(ctx context.Context, root, remote string) Result {
	host, err := RepoHost(ctx, d.GH, root)
	if err == nil {
		return Result{Name: "gh", Level: Pass, Detail: host}
	}
	r := Result{Name: "gh", Level: Fail, Detail: err.Error(), Fix: "install gh and run `gh auth login`"}
	remoteURL, _ := d.Git.Run(ctx, root, "remote", "get-url", remote)
	if host := urlHost(strings.TrimSpace(remoteURL)); host != "" {
		if _, err := d.GH.Run(ctx, root, "auth", "status", "--hostname", host); err != nil {
			r.Detail = firstLine(err.Error())
		}
		r.Fix = "install gh and run `gh auth login --hostname " + host + "`"
	}
	return r
}

// RepoHost returns the host of the GitHub repository gh resolves in dir (github.com, or a GitHub
// Enterprise Server's host), from `gh repo view --json url`. gh resolves the remote its own way
// (SSH aliases, GH_HOST, GHE hosts), so success also means gh can work on the repository. It is
// the one way to find the repo's host: `gh api` doesn't infer it, so every `gh api` call passes
// it as --hostname.
func RepoHost(ctx context.Context, gh GH, dir string) (string, error) {
	out, err := gh.Run(ctx, dir, "repo", "view", "--json", "url")
	if err != nil {
		return "", fmt.Errorf("gh can't resolve the repository: %s", firstLine(err.Error()))
	}
	var repo struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(out, &repo); err != nil {
		return "", fmt.Errorf("decode gh repo view: %w", err)
	}
	host := urlHost(repo.URL)
	if host == "" {
		return "", fmt.Errorf("gh repo view: no host in %q", repo.URL)
	}
	return host, nil
}

// urlHost is the host of a git remote or web URL: https://host/..., ssh://user@host/... or
// scp-like user@host:path. It returns "" when it finds none.
func urlHost(s string) string {
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		return u.Hostname()
	}
	before, _, ok := strings.Cut(s, ":")
	if !ok || strings.Contains(before, "/") {
		return ""
	}
	_, host, found := strings.Cut(before, "@")
	if !found {
		host = before
	}
	return host
}

// ruleset is one rule from GET repos/{owner}/{repo}/rules/branches/{branch}.
type ruleset struct {
	Type       string `json:"type"`
	Parameters struct {
		// Strict: a PR's branch must be up to date with the base before it merges.
		Strict               bool `json:"strict_required_status_checks_policy"`
		RequiredStatusChecks []struct {
			Context string `json:"context"`
		} `json:"required_status_checks"`
	} `json:"parameters"`
}

// RequiredChecks parses the rules API's reply into the required status check names.
func RequiredChecks(rules []byte) ([]string, error) {
	checks, _, err := parseRules(rules)
	return checks, err
}

// parseRules parses the rules API's reply into the required status check names and whether any
// required-status-checks rule is strict (requires branches to be up to date before merging).
func parseRules(rules []byte) (checks []string, strict bool, err error) {
	var rs []ruleset
	if err := json.Unmarshal(rules, &rs); err != nil {
		return nil, false, fmt.Errorf("decode branch rules: %w", err)
	}
	for _, r := range rs {
		if r.Type != "required_status_checks" {
			continue
		}
		strict = strict || r.Parameters.Strict
		for _, c := range r.Parameters.RequiredStatusChecks {
			checks = append(checks, c.Context)
		}
	}
	return checks, strict, nil
}

// mergePolicy refuses merge_policy auto unless the default branch has required status checks:
// auto-merge would otherwise merge a PR the moment it opens. It warns when none of their rules is
// strict: GitHub then never reports a PR behind, and can merge one whose checks ran against an old
// base before rotor updates it.
func (d *Doctor) mergePolicy(ctx context.Context, root string, cfg config.Config, branch string, authed bool) Result {
	r := Result{Name: "merge policy"}
	if cfg.MergePolicy != config.MergeAuto {
		r.Level, r.Detail = Pass, cfg.MergePolicy
		return r
	}
	fix := AutoMergeFix(branch)
	if !authed || branch == "" {
		r.Level, r.Detail, r.Fix = Fail, "auto: can't check "+branch+"'s required status checks", fix
		return r
	}
	checks, strict, err := autoMergeRules(ctx, d.GH, root, branch)
	if err != nil {
		r.Level, r.Detail, r.Fix = Fail, "auto: "+err.Error(), fix
		return r
	}
	r.Level, r.Detail = Pass, "auto, "+branch+" requires "+strings.Join(checks, ", ")
	if !strict {
		r.Level = Warn
		r.Detail += "; auto-merge can land a PR tested against an old base: " + branch +
			" doesn't require branches to be up to date"
		r.Fix = StrictFix(branch)
	}
	return r
}

// MinSquashGit is the oldest git local_squash works with: it builds the squash with
// `git merge-tree --write-tree`.
const MinSquashGit = "2.38"

// localMerge reports local_squash and local_push, when either is set: ignored (a Warn) under a
// configured pr or auto with a remote; otherwise local_push needs a remote and local_squash a git
// of MinSquashGit or newer, and local_accept auto a remote to push to.
func (d *Doctor) localMerge(ctx context.Context, cfg config.Config, remote string) []Result {
	if !cfg.LocalSquash && !cfg.LocalPush {
		return nil
	}
	if cfg.MergePolicy != config.MergeLocal && remote != "" {
		var set []string
		if cfg.LocalSquash {
			set = append(set, "local_squash")
		}
		if cfg.LocalPush {
			set = append(set, "local_push")
		}
		return []Result{{Name: "local merge", Level: Warn,
			Detail: fmt.Sprintf("%s set, but merge_policy is %s: ignored", strings.Join(set, " and "), cfg.MergePolicy),
			Fix:    fmt.Sprintf("remove %s, or set merge_policy = \"local\"", strings.Join(set, " and "))}}
	}
	var rs []Result
	if cfg.LocalSquash {
		rs = append(rs, d.squashGit(ctx, cfg.Root))
	}
	if cfg.LocalPush {
		if remote == "" {
			rs = append(rs, Result{Name: "local push", Level: Fail, Detail: "local_push is on, but the repository has no remote",
				Fix: "add a remote or turn off local_push"})
		} else {
			detail := "accepted jobs are pushed to " + remote
			if cfg.LocalAccept == config.AcceptAuto {
				detail += "; auto-accept on: rotor lands reviewed jobs itself"
			}
			rs = append(rs, Result{Name: "local push", Level: Pass, Detail: detail})
		}
	}
	if cfg.LocalAccept == config.AcceptAuto && remote == "" {
		rs = append(rs, Result{Name: "local accept", Level: Fail, Detail: "local_accept is auto, but the repository has no remote to push to",
			Fix: `add a remote or set local_accept = "human"`})
	}
	return rs
}

// squashGit checks that git can build a squash (MinSquashGit).
func (d *Doctor) squashGit(ctx context.Context, root string) Result {
	r := Result{Name: "local squash"}
	var out string
	var err error
	if d.Exec != nil {
		out, err = d.Exec(ctx, root, "git", "--version")
	} else {
		out, err = d.Git.Run(ctx, root, "--version")
	}
	v, ok := ParseVersion(out)
	switch {
	case err != nil || !ok:
		r.Level, r.Detail = Warn, "couldn't read git's version"
		if err != nil {
			r.Detail += ": " + firstLine(err.Error())
		}
		r.Fix = "check that git " + MinSquashGit + " or newer is on PATH"
	case older(v.String(), MinSquashGit):
		r.Level, r.Detail = Fail, fmt.Sprintf("git %s is older than %s, which local_squash needs (git merge-tree --write-tree)", v, MinSquashGit)
		r.Fix = "update git to " + MinSquashGit + " or newer, or turn off local_squash"
	default:
		r.Level, r.Detail = Pass, "accepted jobs land as one commit (git "+v.String()+")"
	}
	return r
}

// StrictFix is how to make branch's required status checks strict.
func StrictFix(branch string) string {
	return `turn on "Require branches to be up to date before merging" in ` + branch +
		`'s ruleset (its required status checks rule)`
}

// AutoMergeFix is how to make merge_policy auto safe on branch, or stop using it.
func AutoMergeFix(branch string) string {
	return `add a ruleset requiring status checks on ` + branch + `, or set merge_policy = "pr"`
}

// AutoMergeSafe is the auto-merge safety check: it returns branch's required status checks, or an
// error when it has none (auto-merge would merge a PR the moment it opens) or they can't be read.
// doctor runs it for merge_policy auto, and rotor runs it again before enabling auto-merge on a PR.
// Whether the checks are strict is only doctor's advice (mergePolicy), never a refusal.
func AutoMergeSafe(ctx context.Context, gh GH, dir, branch string) ([]string, error) {
	checks, _, err := autoMergeRules(ctx, gh, dir, branch)
	return checks, err
}

// autoMergeRules is AutoMergeSafe that also says whether the required checks are strict.
func autoMergeRules(ctx context.Context, gh GH, dir, branch string) (checks []string, strict bool, err error) {
	host, err := RepoHost(ctx, gh, dir)
	if err != nil {
		return nil, false, fmt.Errorf("can't read %s's rules: %w", branch, err)
	}
	out, err := gh.Run(ctx, dir, "api", "--hostname", host, "repos/{owner}/{repo}/rules/branches/"+branch)
	if err != nil {
		return nil, false, fmt.Errorf("can't read %s's rules: %s", branch, firstLine(err.Error()))
	}
	checks, strict, err = parseRules(out)
	if err != nil {
		return nil, false, err
	}
	if len(checks) == 0 {
		return nil, false, fmt.Errorf("%s has no required status checks: PRs would merge unchecked", branch)
	}
	return checks, strict, nil
}

func (d *Doctor) command(role string, argv []string) Result {
	name := role + " command"
	path, err := d.LookPath(argv[0])
	if err != nil {
		return Result{Name: name, Level: Fail, Detail: argv[0] + " not found on PATH",
			Fix: "install it, or change [" + role + "].command in " + config.FileName}
	}
	return Result{Name: name, Level: Pass, Detail: path}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
