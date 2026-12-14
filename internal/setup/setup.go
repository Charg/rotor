// Package setup implements `rotor init`: it gives a repository a rotor.toml, keeps rotor's state
// out of git, installs (and updates) the mgmt and planner skills and the hook that records their sessions, and makes sure the project's herdr space and its mgmt,
// planner and board terminals exist, with their tabs first in the space in that order.
// Every step is idempotent: a second run changes nothing.
package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/home"
	rolepkg "github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/skills"
)

// Ignored are the .gitignore entries init adds: the local Claude Code settings that hold the
// SessionStart hook (SettingsPath) and the skills rotor installs, which it generates
// (skills.Install). rotor's jobs and state live outside the repository, in the project's data
// directory (config.Config.Data).
var Ignored = []string{
	filepath.ToSlash(SettingsPath),
	skills.Dir(skills.MgmtName) + "/",
	skills.Dir(skills.PlannerName) + "/",
}

// Init sets up one project. Core and App are required; an App that reports app.ErrUnavailable
// makes init skip the space and tabs (headless).
type Init struct {
	// Root is the main checkout.
	Root string
	// Board is the argv of the board terminal: this rotor binary.
	Board []string
	Core  hc.API
	App   app.App
	// Self is the core address of the terminal init runs in ($HC_TERMINAL_ID), or "" outside
	// herdr. With no open recorded space, a single-tab space showing it is adopted.
	Self string
	// Out gets one line per step saying what was found or done.
	Out io.Writer
	// LookPath finds a program on PATH (exec.LookPath); nil finds none.
	LookPath func(string) (string, error)
	// Recipes lists the justfile's recipes (doctor.JustRecipes); nil lists none.
	Recipes doctor.RecipeLister
	// Transcript finds a Claude Code session's transcript (cost.Find), wrapping
	// cost.ErrNoTranscript when it is gone; nil finds none. A role is resumed only when its
	// recorded session's transcript exists.
	Transcript func(id string) (string, error)
	// Tracked lists the files git tracks in a checkout (doctor.GitFiles); nil skips the check
	// that warns about installed skills git still tracks.
	Tracked doctor.FileLister
	// Fresh starts mgmt and the planner with their command even when a session is recorded
	// (rotor init --fresh). Live role terminals are left alone either way.
	Fresh bool

	// data is the project's data directory (config.Config.Data), set once Run loads the config.
	data string
	// repos are the main checkouts of a project's other repos (config.Project), listed in
	// additionalDirectories beside data so mgmt and the planner can read them.
	repos []string
	// multi: the project has a project.toml, which names it and holds the whole-project settings.
	multi bool
}

// Run performs every step in order and stops at the first error.
func (in *Init) Run(ctx context.Context) error {
	if len(in.Board) == 0 {
		return errors.New("init: no board command")
	}
	// A project.toml that doesn't load is reported below, once rotor.toml is written.
	if p, err := config.LoadProject(in.Root); err == nil {
		in.multi = p.Path != ""
	}
	wrote, err := in.writeConfig(ctx)
	if err != nil {
		return err
	}
	p, err := config.LoadProject(in.Root)
	if err != nil {
		return err
	}
	cfg := p.Primary().Config
	if r, ok := p.Checkout(in.Root); ok {
		cfg = r.Config
	}
	in.data = cfg.Data
	if !wrote {
		in.checkVerify(ctx, cfg)
	}
	if p.Path != "" {
		cfg = in.primary(p)
	}
	if err := in.ignore(); err != nil {
		return err
	}
	if err := in.skills(ctx); err != nil {
		return err
	}
	if err := in.hook(); err != nil {
		return err
	}
	if err := in.access(); err != nil {
		return err
	}
	ws, err := in.space(ctx, cfg)
	if err != nil {
		return err
	}
	for _, r := range []struct {
		role  string
		agent config.Agent
	}{{hc.RoleMgmt, cfg.Mgmt}, {hc.RolePlanner, cfg.Planner}, {hc.RoleBoard, config.Agent{Command: in.Board}}} {
		if err := in.terminal(ctx, cfg, ws, r.role, r.agent); err != nil {
			return fmt.Errorf("%s terminal: %w", r.role, err)
		}
	}
	if ws.first != "" {
		// The new space's own first tab, now that the role tabs hold the space.
		if err := app.CloseTerminalTab(ctx, in.App, in.Core, ws.firstShell, ws.first); err != nil {
			return err
		}
	}
	return in.order(ctx, cfg, ws)
}

// primary moves init to project p's primary repo, where mgmt, the planner and the board run
// whichever repo init was run in, and notes the other repos for access. It returns the primary's
// config.
func (in *Init) primary(p *config.Project) config.Config {
	prim := p.Primary()
	in.say("%s: project %s, repos %s", config.ProjectFileName, p.Name, strings.Join(p.Names(), ", "))
	if !config.SamePath(prim.Config.Root, in.Root) {
		in.say("%s: the roles run in the primary repo %s, %s", config.ProjectFileName, prim.Name, prim.Config.Root)
	}
	in.Root = prim.Config.Root
	for _, r := range p.Repos[1:] {
		in.repos = append(in.repos, r.Config.Root)
	}
	for _, ig := range p.Ignored() {
		in.say("%s: warning: repo %s sets %s, which is ignored: set it in %s", ig.Path, ig.Repo, ig.Key, p.Path)
	}
	return prim.Config
}

// TabOrder is the order of the role tabs at the start of the project space.
var TabOrder = []string{hc.RoleMgmt, hc.RolePlanner, hc.RoleBoard}

// order moves the role tabs to the start of the space, in TabOrder, leaving the other tabs after
// them in their order. A tab already in its place isn't moved. Headless, it does nothing; an app
// too old to move tabs leaves them where they are.
func (in *Init) order(ctx context.Context, cfg config.Config, w window) error {
	if w.space == "" {
		return nil
	}
	layout, err := in.App.List(ctx)
	if err != nil {
		return err
	}
	s, ok := layout.Space(w.space)
	if !ok {
		return nil
	}
	tabs := make([]string, len(s.Tabs))
	for i, t := range s.Tabs {
		tabs[i] = t.ID
	}
	pos := 0
	for _, role := range TabOrder {
		tab, err := in.roleTab(ctx, cfg, layout, w.space, role)
		if err != nil {
			return err
		}
		i := slices.Index(tabs, tab)
		if i < 0 {
			continue
		}
		if i != pos {
			if err := in.App.MoveTab(ctx, tab, pos+1); app.IsUnknownCommand(err) {
				in.say("tabs: the herdr app is too old to order them, leaving them as they are")
				return nil
			} else if err != nil {
				return fmt.Errorf("move the %s tab: %w", role, err)
			}
			tabs = slices.Insert(slices.Delete(tabs, i, i+1), pos, tab)
		}
		pos++
	}
	return nil
}

// roleTab returns the tab of the space showing role's live terminal, or "" if none does.
func (in *Init) roleTab(ctx context.Context, cfg config.Config, layout app.Layout, space, role string) (string, error) {
	ts, err := hc.ListByLabels(ctx, in.Core, map[string]string{hc.LabelProject: cfg.Project, hc.LabelRole: role}, false)
	if err != nil {
		return "", err
	}
	for _, t := range ts {
		if !t.Live() {
			continue
		}
		if s, tab, ok := layout.Tab(t.Label(app.LabelTab)); ok && s.ID == space {
			return tab.ID, nil
		}
	}
	return "", nil
}

func (in *Init) say(format string, args ...any) {
	if in.Out != nil {
		fmt.Fprintf(in.Out, format+"\n", args...)
	}
}

// writeConfig writes the default rotor.toml, with verify set from the justfile, unless one exists.
// It reports whether it wrote one.
func (in *Init) writeConfig(ctx context.Context) (bool, error) {
	path := filepath.Join(in.Root, config.FileName)
	if _, err := os.Lstat(path); err == nil {
		in.say("%s: present", config.FileName)
		return false, nil
	}
	verify, why := in.detectVerify(ctx)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		in.say("%s: present", config.FileName)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	content := DefaultConfig(config.Default(in.Root).Project, verify)
	if in.multi {
		content = projectLine.ReplaceAllLiteralString(content, "# "+config.ProjectFileName+" names the project and holds the whole-project settings.")
	}
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	in.say("%s: written with the defaults, edit it to taste", config.FileName)
	if len(verify) > 0 {
		in.say("%s: verify set to %s", config.FileName, strings.Join(verify, ", "))
	} else {
		in.say("%s: warning: verify left unset (%s), so workers and graders will skip verification; "+
			"add lint and test recipes to the justfile, or %s", config.FileName, why, doctor.VerifyFix)
	}
	return true, nil
}

// projectLine is the project key of DefaultConfig, which a repo of a project with a project.toml
// doesn't set.
var projectLine = regexp.MustCompile(`(?m)^project = ".*"$`)

// detectVerify returns the verify commands for a new rotor.toml: `just lint` and `just test`,
// whichever recipes the justfile has, prefixed with `nix develop -c` when just isn't on PATH but
// the checkout has a flake.nix. With none it says why.
func (in *Init) detectVerify(ctx context.Context) ([]string, string) {
	if in.Recipes == nil {
		return nil, "can't list just recipes"
	}
	prefix, nix := "", false
	if _, err := in.lookPath("just"); err != nil {
		if _, err := os.Stat(filepath.Join(in.Root, "flake.nix")); err != nil {
			return nil, "just not found on PATH and no flake.nix"
		}
		prefix, nix = "nix develop -c ", true
	}
	recipes, err := in.Recipes(ctx, in.Root, nix)
	if err != nil {
		return nil, err.Error()
	}
	var verify []string
	for _, r := range []string{"lint", "test"} {
		if slices.Contains(recipes, r) {
			verify = append(verify, prefix+"just "+r)
		}
	}
	if len(verify) == 0 {
		return nil, "the justfile has no lint or test recipe"
	}
	return verify, ""
}

// checkVerify prints the verify check (doctor.CheckVerify) of an existing rotor.toml when it warns
// or fails. Init doesn't fail because of it.
func (in *Init) checkVerify(ctx context.Context, cfg config.Config) {
	recipes := in.Recipes
	if recipes == nil {
		recipes = func(context.Context, string, bool) ([]string, error) {
			return nil, errors.New("can't list just recipes")
		}
	}
	r := doctor.CheckVerify(ctx, in.Root, cfg.Verify, in.lookPath, recipes)
	if r.Level == doctor.Pass {
		return
	}
	in.say("%s: %s: verify: %s", config.FileName, r.Level, r.Detail)
	if r.Fix != "" {
		in.say("%s: fix: %s", config.FileName, r.Fix)
	}
}

func (in *Init) lookPath(p string) (string, error) {
	if in.LookPath == nil {
		return "", errors.New(p + " not found on PATH")
	}
	return in.LookPath(p)
}

// SkillPath and PlannerSkillPath are where init installs the mgmt and planner skills, relative to
// the main checkout (skills.Path).
var (
	SkillPath        = filepath.FromSlash(skills.Path(skills.MgmtName))
	PlannerSkillPath = filepath.FromSlash(skills.Path(skills.PlannerName))
)

// skills brings the installed skills up to date with this rotor (skills.Install: a missing or
// outdated one is written, a symlinked one left alone) and says how to untrack those git still
// tracks. Init never stages or commits.
func (in *Init) skills(ctx context.Context) error {
	cs, err := skills.Install(in.Root)
	var managed []string
	for _, c := range cs {
		rel := skills.Path(c.Name)
		switch c.State {
		case skills.Written:
			in.say("%s: written: %s", rel, aboutSkill(c.Name))
		case skills.Updated:
			in.say("%s: updated to this rotor's version (rotor owns it: put project rules in AGENTS.md)", rel)
		case skills.Linked:
			in.say("%s: a symlink, left alone", rel)
		default:
			in.say("%s: current", rel)
		}
		if c.State != skills.Linked {
			managed = append(managed, c.Name)
		}
	}
	if err != nil {
		return err
	}
	in.untrack(ctx, managed)
	return nil
}

// untrack warns about the skills of names git still tracks (a project from before rotor generated
// them) and prints the command that untracks them. It runs nothing.
func (in *Init) untrack(ctx context.Context, names []string) {
	if in.Tracked == nil || len(names) == 0 {
		return
	}
	files, err := in.Tracked(ctx, in.Root)
	if err != nil {
		in.say("skills: warning: can't list the files git tracks: %v", err)
		return
	}
	var tracked []string
	for _, n := range names {
		if skills.Tracked(files, n) {
			tracked = append(tracked, n)
		}
	}
	if len(tracked) == 0 {
		return
	}
	dirs := make([]string, len(tracked))
	for i, n := range tracked {
		dirs[i] = skills.Dir(n)
	}
	in.say("skills: warning: git tracks %s, which rotor now generates and keeps current; untrack it with `%s` and commit that with .gitignore",
		strings.Join(dirs, ", "), skills.UntrackCommand(tracked))
}

func aboutSkill(name string) string {
	for _, s := range skills.All {
		if s.Name == name {
			return s.About
		}
	}
	return name
}

// ignore appends the Ignored entries .gitignore lacks.
func (in *Init) ignore() error {
	path := filepath.Join(in.Root, ".gitignore")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	missing := MissingIgnores(b)
	if len(missing) == 0 {
		in.say(".gitignore: ignores %s", strings.Join(Ignored, " "))
		return nil
	}
	var add bytes.Buffer
	if len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
		add.WriteByte('\n')
	}
	for _, e := range missing {
		add.WriteString(e + "\n")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(add.Bytes())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("update %s: %w", path, err)
	}
	in.say(".gitignore: added %s", strings.Join(missing, " "))
	return nil
}

// MissingIgnores returns the Ignored entries a .gitignore's content doesn't list. An entry counts
// as listed with or without its leading or trailing slash.
func MissingIgnores(gitignore []byte) []string {
	have := map[string]bool{}
	for line := range strings.SplitSeq(string(gitignore), "\n") {
		have[strings.Trim(strings.TrimSpace(line), "/")] = true
	}
	var missing []string
	for _, e := range Ignored {
		if !have[strings.Trim(e, "/")] {
			missing = append(missing, e)
		}
	}
	return missing
}

// window is the app as init sees it. A zero window means headless.
type window struct {
	space  string
	layout app.Layout
	// first is the tab space.new made with a new space, and the shell the app started in it. The
	// space can't be empty, so it is closed only once the role tabs exist.
	first, firstShell string
}

// space finds the project's space from app.json, or adopts the single-tab space init runs in
// (see current), or creates one, and records it there.
func (in *Init) space(ctx context.Context, cfg config.Config) (window, error) {
	layout, err := in.App.List(ctx)
	if errors.Is(err, app.ErrUnavailable) {
		in.say("herdr app: not available, skipping the space and tabs (headless)")
		return window{}, nil
	}
	if err != nil {
		return window{}, err
	}
	st, err := app.LoadState(in.data)
	if err != nil {
		return window{}, err
	}
	if st.SpaceID != "" {
		if s, ok := layout.Space(st.SpaceID); ok {
			in.say("space %s: %s", s.Name, s.ID)
			return window{space: s.ID, layout: layout}, nil
		}
		in.say("space %s: gone from the app", st.SpaceID)
	}
	if s, ok := in.current(layout); ok {
		if err := app.SaveState(in.data, app.State{SpaceID: s.ID}); err != nil {
			return window{}, err
		}
		in.say("space %s: using the current space %s", s.Name, s.ID)
		return window{space: s.ID, layout: layout}, nil
	}
	cr, err := in.App.NewSpace(ctx, app.NewSpace{Name: cfg.Project, Folder: in.Root, Focus: new(false)})
	if err != nil {
		return window{}, err
	}
	if err := app.SaveState(in.data, app.State{SpaceID: cr.Space}); err != nil {
		return window{}, err
	}
	in.say("space %s: created %s", cfg.Project, cr.Space)
	return window{space: cr.Space, layout: layout, first: cr.Tab, firstShell: cr.Terminal}, nil
}

// current returns the space showing the terminal init runs in, if init can adopt it: it has
// exactly one tab and its folder is the main checkout or unset.
func (in *Init) current(layout app.Layout) (app.Space, bool) {
	if in.Self == "" {
		return app.Space{}, false
	}
	s, _, ok := layout.FindTerminal(in.Self)
	if !ok || len(s.Tabs) != 1 || (s.Folder != "" && !sameDir(s.Folder, in.Root)) {
		return app.Space{}, false
	}
	return s, true
}

// sameDir reports whether a and b name the same directory, through symlinks.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	return err == nil && ra == rb
}

// inSpace reports whether t is labelled into a tab of the window's space that still exists.
func (w window) inSpace(t hc.Terminal) bool {
	if w.space == "" || t.Label(app.LabelSpace) != w.space {
		return false
	}
	s, _, ok := w.layout.Tab(t.Label(app.LabelTab))
	return ok && s.ID == w.space
}

// terminal makes sure role's terminal is running and, with the app, shown in its own tab. Exited
// ones are removed from the core. A role with no live terminal is restarted in the space's tab
// named after it (see roleTab), or else in a new tab; other exited ones' tabs are closed.
func (in *Init) terminal(ctx context.Context, cfg config.Config, w window, role string, agent config.Agent) error {
	labels := map[string]string{hc.LabelProject: cfg.Project, hc.LabelRole: role}
	ts, err := hc.ListByLabels(ctx, in.Core, labels, true)
	if err != nil {
		return err
	}
	var live, exited []hc.Terminal
	for _, t := range ts {
		if t.Live() {
			live = append(live, t)
		} else {
			exited = append(exited, t)
		}
	}
	if len(live) > 1 {
		in.say("%s: %d terminals carry its labels, using %s", role, len(live), live[0].Address)
	}
	if len(live) > 0 {
		t := live[0]
		if w.space == "" || w.inSpace(t) {
			in.say("%s: running as %s", role, t.Address)
			return nil
		}
		return in.move(ctx, w, role, t)
	}

	tab, ok := w.roleTab(role, in.Self, exited)
	var leftovers []string
	for _, x := range exited {
		if ok && x.Label(app.LabelTab) == tab.ID {
			leftovers = append(leftovers, x.Address)
			continue
		}
		xtab := ""
		if w.inSpace(x) {
			xtab = x.Label(app.LabelTab)
		}
		if err := app.CloseTerminalTab(ctx, in.App, in.Core, x.Address, xtab); err != nil {
			return err
		}
	}
	argv, session := in.launch(role, agent)
	p := hc.RunParams{Argv: argv, Cwd: in.Root, Labels: labels, Name: cfg.Project + "-" + role}
	if role == hc.RoleMgmt || role == hc.RolePlanner {
		// Its SessionStart hook (`rotor role session`) records the session under this role, and
		// its skill finds the jobs at $ROTOR_JOBS.
		p.Env = map[string]string{rolepkg.Env: role, home.JobsEnv: filepath.Join(cfg.Data, home.Jobs)}
	}
	p.Env = home.PassEnv(p.Env)
	if ok {
		for _, pane := range tab.Terminals {
			leftovers = append(leftovers, pane.Terminal)
		}
		return in.restart(ctx, w, role, tab.ID, p, session, leftovers)
	}
	t, newTab, err := app.OpenTerminalTab(ctx, in.App, in.Core, w.space, role, p)
	if err != nil {
		return err
	}
	if newTab.ID == "" {
		in.say("%s: %s", role, started(t.Address, session))
	} else {
		in.say("%s: %s in tab %s", role, started(t.Address, session), newTab.ID)
	}
	return nil
}

// started says how a role's terminal at addr started: resuming session, or fresh when it is "".
func started(addr, session string) string {
	if session == "" {
		return "started " + addr
	}
	return "resumed session " + session + " as " + addr
}

// launch returns the argv init starts role with, and the session it resumes ("" for none). mgmt
// and the planner resume their recorded session (role.Load) with their Resume command, unless
// init runs with Fresh, the role has no Resume, or the session's transcript is gone; then, as
// every other role, they run their Command, a config.SessionPlaceholder in it becoming a fresh
// id. When a recorded session isn't resumed, it says why.
func (in *Init) launch(role string, agent config.Agent) ([]string, string) {
	fresh, _ := dispatch.ExpandSession(agent.Command)
	if role != hc.RoleMgmt && role != hc.RolePlanner {
		return fresh, ""
	}
	rec, err := rolepkg.Load(in.data, role)
	if err != nil {
		in.say("%s: warning: can't read its session record, starting it fresh: %v", role, err)
		return fresh, ""
	}
	id := rec.Session
	if id == "" {
		return fresh, ""
	}
	if in.Fresh {
		in.say("%s: not resuming session %s: --fresh", role, id)
		return fresh, ""
	}
	argv, err := dispatch.ResumeArgv(agent, id, in.Transcript)
	switch {
	case errors.Is(err, dispatch.ErrNoResume):
		in.say("%s: not resuming session %s: %s.resume isn't set", role, id, role)
		return fresh, ""
	case errors.Is(err, cost.ErrNoTranscript):
		in.say("%s: not resuming session %s: its transcript is gone", role, id)
		return fresh, ""
	case err != nil:
		in.say("%s: not resuming session %s: %v", role, id, err)
		return fresh, ""
	}
	return argv, id
}

// roleTab returns the tab of the window's space init restarts role in: one named after the role
// that doesn't show the terminal init runs in, preferring one an exited role terminal is labelled
// into. After a core restart the app still shows the role tabs, but the core has lost their
// terminals, so the tab is found by its name.
func (w window) roleTab(role, self string, exited []hc.Terminal) (app.Tab, bool) {
	s, ok := w.layout.Space(w.space)
	if w.space == "" || !ok {
		return app.Tab{}, false
	}
	usable := func(t app.Tab) bool {
		return t.Name == role && !slices.ContainsFunc(t.Terminals, func(p app.Pane) bool { return self != "" && p.Terminal == self })
	}
	for _, x := range exited {
		for _, t := range s.Tabs {
			if t.ID == x.Label(app.LabelTab) && usable(t) {
				return t, true
			}
		}
	}
	i := slices.IndexFunc(s.Tabs, usable)
	if i < 0 {
		return app.Tab{}, false
	}
	return s.Tabs[i], true
}

// restart starts role's command, p (resuming session, unless ""), in its existing tab: labelled into the tab, it waits for the
// app to show it there, then ends what else the tab showed (leftovers: an exited role terminal, a
// shell). On failure the new terminal is undone and the tab stays open.
func (in *Init) restart(ctx context.Context, w window, role, tab string, p hc.RunParams, session string, leftovers []string) error {
	p.Labels = maps.Clone(p.Labels)
	p.Labels[app.LabelSpace], p.Labels[app.LabelTab] = w.space, tab
	t, err := in.Core.Run(ctx, p)
	if err != nil {
		return err
	}
	if _, _, err := app.WaitShownOrExited(ctx, in.App, in.Core, t.Address, tab); err != nil {
		rb, cancel := app.Rollback(ctx)
		defer cancel()
		return errors.Join(err, app.CloseTerminalTab(rb, nil, in.Core, t.Address, ""))
	}
	in.say("%s: %s in its tab %s", role, started(t.Address, session), tab)
	return in.drop(ctx, t.Address, leftovers)
}

// drop ends and removes the terminals a tab showed before keep took it over.
func (in *Init) drop(ctx context.Context, keep string, leftovers []string) error {
	var errs []error
	for _, addr := range leftovers {
		if addr != keep {
			errs = append(errs, app.CloseTerminalTab(ctx, nil, in.Core, addr, ""))
		}
	}
	return errors.Join(errs...)
}

// move shows a running terminal whose space or tab was closed in a new tab of the space.
func (in *Init) move(ctx context.Context, w window, role string, t hc.Terminal) error {
	cr, err := in.App.NewTab(ctx, app.NewTab{Space: w.space, Name: role, Folder: in.Root, Focus: new(false)})
	if err != nil {
		return err
	}
	if _, err := in.Core.Label(ctx, t.Address, map[string]string{app.LabelSpace: w.space, app.LabelTab: cr.Tab}); err != nil {
		return errors.Join(err, app.CloseTerminalTab(ctx, in.App, in.Core, cr.Terminal, cr.Tab))
	}
	if _, err := app.WaitShown(ctx, in.App, t.Address, cr.Tab); err != nil {
		// Leave the terminal running; only the new tab goes.
		return errors.Join(err, app.CloseTerminalTab(ctx, in.App, in.Core, cr.Terminal, cr.Tab))
	}
	in.say("%s: running as %s, moved into tab %s", role, t.Address, cr.Tab)
	// The tab's shell gives way to the moved terminal, now that the app shows it there.
	return in.drop(ctx, t.Address, []string{cr.Terminal})
}
