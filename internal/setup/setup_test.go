package setup_test

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/setup"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/skills"
)

const board = "/opt/rotor/bin/rotor"

type env struct {
	root string
	data string // the project's data directory
	core *hctest.Fake
	app  *apptest.Fake
	out  bytes.Buffer
}

// newEnv returns a project directory named home and fakes wired so that terminals the app starts
// with a tab (placeholder shells) live in the fake core, as they do in herdr.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{root: testutil.Mkdir(t, t.TempDir(), "home"), core: hctest.New(), app: apptest.New()}
	testutil.DataHome(t)
	data, err := home.Project("home")
	if err != nil {
		t.Fatal(err)
	}
	e.data = data
	// The app shows a terminal labelled into one of its tabs there.
	e.core.After("terminal.run", func(c hctest.Call) {
		p := c.Params.(hc.RunParams)
		if tab := p.Labels[app.LabelTab]; tab != "" {
			ts, _ := e.core.List(context.Background(), hc.ListParams{Labels: p.Labels})
			for _, term := range ts {
				e.adopt(t, tab, term.Address)
			}
		}
	})
	e.core.After("terminal.label", func(c hctest.Call) {
		p := c.Params.(hctest.LabelCall)
		if tab := p.Labels[app.LabelTab]; tab != "" {
			term, _ := e.core.Get(context.Background(), p.Terminal)
			e.adopt(t, tab, term.Address)
		}
	})
	e.app.NewTerminal = func(folder string, argv []string) string {
		term, err := e.core.Run(context.Background(), hc.RunParams{Argv: argv, Cwd: folder})
		if err != nil {
			t.Errorf("placeholder: %v", err)
		}
		return term.Address
	}
	return e
}

func (e *env) adopt(t *testing.T, tab, addr string) {
	if err := e.app.AddTerminal(tab, addr); err != nil {
		t.Errorf("adopt %s into %s: %v", addr, tab, err)
	}
}

func (e *env) init(t *testing.T) { t.Helper(); e.initFrom(t, "") }

// initFrom runs init as from the terminal self ($HC_TERMINAL_ID), "" outside herdr.
func (e *env) initFrom(t *testing.T, self string) {
	t.Helper()
	in := &setup.Init{Root: e.root, Board: []string{board}, Core: e.core, App: e.app, Out: &e.out, Self: self}
	if err := in.Run(t.Context()); err != nil {
		t.Fatalf("init: %v\n%s", err, e.out.String())
	}
	t.Log("\n" + e.out.String())
}

// files returns the contents of everything under root.
func (e *env) files(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(e.root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return err
		}
		b, err := os.ReadFile(path)
		out[strings.TrimPrefix(path, e.root+"/")] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *env) mutations() []string {
	var out []string
	for _, c := range e.core.Calls() {
		switch c.Method {
		case "terminal.list", "terminal.get", "server.status":
		default:
			out = append(out, c.Method)
		}
	}
	for _, c := range e.app.Calls() {
		if c.Command != "ls" {
			out = append(out, c.Command)
		}
	}
	return out
}

func (e *env) role(t *testing.T, role string) hc.Terminal {
	t.Helper()
	ts, err := e.core.List(t.Context(), hc.ListParams{Labels: map[string]string{hc.LabelProject: "home", hc.LabelRole: role}})
	if err != nil || len(ts) != 1 {
		t.Fatalf("%s terminals = %+v, %v; want one", role, ts, err)
	}
	return ts[0]
}

func TestInitTwiceChangesNothing(t *testing.T) {
	e := newEnv(t)
	e.init(t)

	// First run: config, gitignore, space, and mgmt, planner and board in their own tabs.
	files := e.files(t)
	if cfg, err := config.Load(e.root); err != nil || cfg.Path == "" || cfg.Project != "home" {
		t.Fatalf("rotor.toml: %+v, %v", cfg, err)
	}
	if got := files[".gitignore"]; got != ".claude/settings.local.json\n.claude/skills/rotor-mgmt/\n.claude/skills/rotor-planner/\n.claude/skills/rotor-director/\n" {
		t.Fatalf(".gitignore = %q", got)
	}
	if got := files[setup.SkillPath]; got != string(skills.Mgmt) {
		t.Errorf("mgmt skill = %q", got)
	}
	if got := files[setup.PlannerSkillPath]; got != string(skills.Planner) {
		t.Errorf("planner skill = %q", got)
	}
	st, err := app.LoadState(e.data)
	if err != nil {
		t.Fatal(err)
	}
	space, ok := e.app.Layout().Space(st.SpaceID)
	if !ok || space.Name != "home" || space.Folder != e.root {
		t.Fatalf("space %q: %+v, %v", st.SpaceID, space, ok)
	}
	tabs := map[string]string{}
	for _, tb := range space.Tabs {
		tabs[tb.Name] = tb.ID
	}
	for role, argv := range map[string][]string{hc.RoleMgmt: {"claude"}, hc.RoleBoard: {board}, hc.RolePlanner: {"claude"}} {
		term := e.role(t, role)
		if !slices.Equal(term.Argv, argv) || term.Cwd != e.root || term.Name != "home-"+role {
			t.Errorf("%s terminal = %+v", role, term)
		}
		if term.Label(app.LabelSpace) != st.SpaceID || term.Label(app.LabelTab) == "" || term.Label(app.LabelTab) != tabs[role] {
			t.Errorf("%s labels = %v, tabs %v", role, term.Labels, tabs)
		}
	}
	// The placeholder shells the app started with each tab are gone.
	if all, _ := e.core.List(t.Context(), hc.ListParams{All: true}); len(all) != 3 {
		t.Errorf("core terminals = %+v, want only mgmt, planner and board", all)
	}

	// Second run: nothing changes.
	before := len(e.mutations())
	e.out.Reset()
	e.init(t)
	if got := e.mutations()[before:]; len(got) > 0 {
		t.Errorf("second run made changes: %v\n%s", got, e.out.String())
	}
	if after := e.files(t); !maps.Equal(after, files) {
		t.Errorf("second run changed files:\nbefore %v\nafter  %v", files, after)
	}
}

// A project set up before the planner existed gets just the planner.
func TestInitAddsPlanner(t *testing.T) {
	for _, headless := range []bool{false, true} {
		t.Run(map[bool]string{false: "app", true: "headless"}[headless], func(t *testing.T) {
			e := newEnv(t)
			e.app.SetUnavailable(headless)
			e.init(t)
			mgmt, brd, planner := e.role(t, hc.RoleMgmt), e.role(t, hc.RoleBoard), e.role(t, hc.RolePlanner)
			tab := planner.Label(app.LabelTab)
			if _, err := e.core.Kill(t.Context(), planner.Address); err != nil {
				t.Fatal(err)
			}
			if err := e.core.Remove(t.Context(), planner.Address); err != nil {
				t.Fatal(err)
			}
			if !headless {
				if err := e.app.CloseTab(t.Context(), tab); err != nil {
					t.Fatal(err)
				}
			}

			runs := len(e.core.CallsTo("terminal.run"))
			e.init(t)
			var started []string
			for _, p := range e.core.CallsTo("terminal.run")[runs:] {
				if role := p.(hc.RunParams).Labels[hc.LabelRole]; role != "" {
					started = append(started, role)
				}
			}
			if !slices.Equal(started, []string{hc.RolePlanner}) {
				t.Errorf("started %v, want only the planner", started)
			}
			if got := e.role(t, hc.RoleMgmt); got.Address != mgmt.Address {
				t.Errorf("mgmt = %s, want %s kept", got.Address, mgmt.Address)
			}
			if got := e.role(t, hc.RoleBoard); got.Address != brd.Address {
				t.Errorf("board = %s, want %s kept", got.Address, brd.Address)
			}
			got := e.role(t, hc.RolePlanner)
			if !slices.Equal(got.Argv, []string{"claude"}) || got.Cwd != e.root || got.Name != "home-planner" {
				t.Errorf("planner = %+v", got)
			}
			if !headless {
				if _, tb, ok := e.app.Layout().Tab(got.Label(app.LabelTab)); !ok || tb.Name != hc.RolePlanner {
					t.Errorf("planner tab = %+v, %v", tb, ok)
				}
			}
		})
	}
}

func TestInitHeadless(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	e.init(t)
	if !strings.Contains(e.out.String(), "headless") {
		t.Errorf("output does not say headless:\n%s", e.out.String())
	}
	if _, err := os.Stat(filepath.Join(e.data, app.StateFile)); !os.IsNotExist(err) {
		t.Errorf("headless init wrote %s: %v", app.StateFile, err)
	}
	for _, role := range []string{hc.RoleMgmt, hc.RoleBoard, hc.RolePlanner} {
		if term := e.role(t, role); term.Label(app.LabelSpace) != "" || term.Label(app.LabelTab) != "" {
			t.Errorf("%s labels = %v, want no app labels", role, term.Labels)
		}
	}
	files := e.files(t)
	before := len(e.mutations())
	e.init(t)
	if got := e.mutations()[before:]; len(got) > 0 {
		t.Errorf("second run made changes: %v", got)
	}
	if !maps.Equal(e.files(t), files) {
		t.Error("second run changed files")
	}
}

func TestInitRecreatesClosedSpace(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	old, _ := app.LoadState(e.data)
	mgmt, brd := e.role(t, hc.RoleMgmt), e.role(t, hc.RoleBoard)
	space, _ := e.app.Layout().Space(old.SpaceID)
	for _, tb := range space.Tabs {
		if err := e.app.CloseTab(t.Context(), tb.ID); err != nil {
			t.Fatal(err)
		}
	}

	runs := len(e.core.CallsTo("terminal.run"))
	e.init(t)
	st, _ := app.LoadState(e.data)
	if st.SpaceID == "" || st.SpaceID == old.SpaceID {
		t.Fatalf("space id = %q, want a new one (old %q)", st.SpaceID, old.SpaceID)
	}
	// The running terminals move into the new space; the only runs are the app's placeholders.
	for _, p := range e.core.CallsTo("terminal.run")[runs:] {
		if p.(hc.RunParams).Labels[hc.LabelRole] != "" {
			t.Errorf("started a new rotor terminal: %+v", p)
		}
	}
	for _, want := range []hc.Terminal{mgmt, brd} {
		got := e.role(t, want.Labels[hc.LabelRole])
		if got.Address != want.Address || got.Label(app.LabelSpace) != st.SpaceID {
			t.Errorf("%s = %s in space %s, want %s in %s", want.Labels[hc.LabelRole], got.Address, got.Label(app.LabelSpace), want.Address, st.SpaceID)
		}
		if _, tb, ok := e.app.Layout().Tab(got.Label(app.LabelTab)); !ok || tb.Name != want.Labels[hc.LabelRole] {
			t.Errorf("%s tab = %+v, %v", want.Labels[hc.LabelRole], tb, ok)
		}
	}
}

func TestInitRestartsExitedTerminal(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	brd := e.role(t, hc.RoleBoard)
	if err := e.core.Finish(brd.Address, 0); err != nil {
		t.Fatal(err)
	}
	tabs := e.count("tab.new")
	e.init(t)
	got := e.role(t, hc.RoleBoard)
	if got.Address == brd.Address || got.Label(app.LabelTab) != brd.Label(app.LabelTab) {
		t.Errorf("board = %+v, want a new terminal in the exited board's tab %s", got, brd.Label(app.LabelTab))
	}
	if _, tb, ok := e.app.Layout().FindTerminal(got.Address); !ok || tb.ID != brd.Label(app.LabelTab) {
		t.Errorf("app shows the board in %+v, %v; want tab %s", tb, ok, brd.Label(app.LabelTab))
	}
	if n := e.count("tab.new") - tabs; n != 0 {
		t.Errorf("init made %d tabs, want the board's reused", n)
	}
	if _, err := e.core.Get(t.Context(), brd.Address); !hc.IsKind(err, hc.KindNotFound) {
		t.Errorf("exited board %s still in the core: %v", brd.Address, err)
	}
	if got := e.tabNames(t); !slices.Equal(got, roleOrder) {
		t.Errorf("tabs = %v, want %v", got, roleOrder)
	}
	if !strings.Contains(e.out.String(), "board: started "+got.Address+" in its tab "+brd.Label(app.LabelTab)) {
		t.Errorf("output doesn't say the board restarted in its tab:\n%s", e.out.String())
	}
}

// loseTerminals removes the role terminals from the core but leaves their tabs, as after
// herdr-core restarts: the app still shows the tabs, the new core knows none of their terminals.
func (e *env) loseTerminals(t *testing.T, roles ...string) {
	t.Helper()
	for _, role := range roles {
		term := e.role(t, role)
		if _, err := e.core.Kill(t.Context(), term.Address); err != nil {
			t.Fatal(err)
		}
		if err := e.core.Remove(t.Context(), term.Address); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInitReusesRoleTabsAfterCoreRestart(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	tabIDs := map[string]string{}
	for _, role := range roleOrder {
		tabIDs[role] = e.role(t, role).Label(app.LabelTab)
	}
	e.loseTerminals(t, roleOrder...)
	tabs := e.count("tab.new")
	e.init(t)
	if n := e.count("tab.new") - tabs; n != 0 {
		t.Errorf("init made %d tabs, want the role tabs reused", n)
	}
	if got := e.tabNames(t); !slices.Equal(got, roleOrder) {
		t.Errorf("tabs = %v, want %v", got, roleOrder)
	}
	for _, role := range roleOrder {
		term := e.role(t, role)
		if !term.Live() || term.Label(app.LabelTab) != tabIDs[role] {
			t.Errorf("%s = %+v, want it running in its tab %s", role, term, tabIDs[role])
		}
	}
	if all, _ := e.core.List(t.Context(), hc.ListParams{All: true}); len(all) != 3 {
		t.Errorf("core terminals = %+v, want only mgmt, planner and board", all)
	}
	n := len(e.mutations())
	e.init(t)
	if got := e.mutations()[n:]; len(got) > 0 {
		t.Errorf("second run made changes: %v", got)
	}
}

// A role tab showing the terminal init runs in is left to it: the role gets a new tab.
func TestInitSkipsRoleTabRunningInit(t *testing.T) {
	e := newEnv(t)
	cr, err := e.app.NewSpace(t.Context(), app.NewSpace{Name: "scratch", Folder: e.root, Tab: hc.RoleMgmt})
	if err != nil {
		t.Fatal(err)
	}
	e.initFrom(t, cr.Terminal)
	if got, want := e.tabNames(t), append(slices.Clone(roleOrder), hc.RoleMgmt); !slices.Equal(got, want) {
		t.Errorf("tabs = %v, want %v", got, want)
	}
	if tab := e.role(t, hc.RoleMgmt).Label(app.LabelTab); tab == cr.Tab {
		t.Errorf("mgmt started in init's own tab %s", tab)
	}
	if _, tb, ok := e.app.Layout().FindTerminal(cr.Terminal); !ok || tb.ID != cr.Tab {
		t.Errorf("init's terminal shown in %+v, %v; want its tab %s", tb, ok, cr.Tab)
	}
}

// If the core can't start the role, its tab stays open and nothing is left running.
func TestInitRestartInTabFailure(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	tab := e.role(t, hc.RoleBoard).Label(app.LabelTab)
	e.loseTerminals(t, hc.RoleBoard)
	e.core.Fail("terminal.run", hctest.ErrorKind("terminal.run", hc.KindSpawnFailed, "no such program"))
	in := &setup.Init{Root: e.root, Board: []string{board}, Core: e.core, App: e.app}
	if err := in.Run(t.Context()); !hc.IsKind(err, hc.KindSpawnFailed) {
		t.Fatalf("init = %v, want spawn_failed", err)
	}
	if _, tb, ok := e.app.Layout().Tab(tab); !ok || tb.Name != hc.RoleBoard {
		t.Errorf("board tab %s = %+v, %v; want it open", tab, tb, ok)
	}
	ts, _ := e.core.List(t.Context(), hc.ListParams{All: true, Labels: map[string]string{hc.LabelRole: hc.RoleBoard}})
	if len(ts) != 0 {
		t.Errorf("board terminals = %+v, want none", ts)
	}
}

func TestInitHeadlessRemovesExited(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	e.init(t)
	brd := e.role(t, hc.RoleBoard)
	if err := e.core.Finish(brd.Address, 0); err != nil {
		t.Fatal(err)
	}
	e.init(t)
	if got := e.role(t, hc.RoleBoard); got.Address == brd.Address {
		t.Errorf("board not restarted: %+v", got)
	}
	if all, _ := e.core.List(t.Context(), hc.ListParams{All: true}); len(all) != 3 {
		t.Errorf("core terminals = %+v, want only the live mgmt, planner and board", all)
	}
}

func TestInitKeepsExistingFiles(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	toml := "project = \"other\"\nmerge_policy = \"local\"\n"
	testutil.WriteFile(t, e.root, config.FileName, toml)
	testutil.WriteFile(t, e.root, ".gitignore", "bin\n/.rotor")
	e.init(t)
	files := e.files(t)
	if files[config.FileName] != toml {
		t.Errorf("rotor.toml rewritten: %q", files[config.FileName])
	}
	if got := files[".gitignore"]; got != "bin\n/.rotor\n.claude/settings.local.json\n.claude/skills/rotor-mgmt/\n.claude/skills/rotor-planner/\n.claude/skills/rotor-director/\n" {
		t.Errorf(".gitignore = %q", got)
	}
	// The config's project names the terminals.
	ts, _ := e.core.List(t.Context(), hc.ListParams{Labels: map[string]string{hc.LabelProject: "other"}})
	if len(ts) != 3 {
		t.Errorf("terminals for project other = %+v", ts)
	}
}

func TestInitRunFailure(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	brd := e.role(t, hc.RoleBoard)
	if _, err := e.core.Kill(t.Context(), brd.Address); err != nil {
		t.Fatal(err)
	}
	if err := e.app.CloseTab(t.Context(), brd.Label(app.LabelTab)); err != nil {
		t.Fatal(err)
	}
	e.app.NewTerminal = nil // placeholders stay out of the failing core
	e.core.Fail("terminal.run", hctest.ErrorKind("terminal.run", hc.KindSpawnFailed, "no such program"))
	in := &setup.Init{Root: e.root, Board: []string{board}, Core: e.core, App: e.app}
	if err := in.Run(t.Context()); !hc.IsKind(err, hc.KindSpawnFailed) {
		t.Fatalf("init = %v, want spawn_failed", err)
	}
	// The tab made for the board is closed again; init stopped there.
	var names []string
	for _, tb := range e.app.Layout().Spaces[0].Tabs {
		names = append(names, tb.Name)
	}
	if !slices.Equal(names, []string{hc.RoleMgmt, hc.RolePlanner}) {
		t.Errorf("tabs = %v, want mgmt and planner", names)
	}
}

// Init owns the installed skills: it writes a missing one, replaces an outdated one, leaves a
// current one unwritten and a symlinked one alone, and a second run changes nothing.
func TestInitSkills(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	testutil.WriteFile(t, e.root, setup.SkillPath, "rotor feature ls")
	testutil.WriteFile(t, e.root, "skills/rotor-planner/SKILL.md", "source")
	if err := os.Symlink("../../skills/rotor-planner", filepath.Join(e.root, ".claude/skills/rotor-planner")); err != nil {
		t.Fatal(err)
	}
	e.init(t)
	files := e.files(t)
	if got := files[setup.SkillPath]; got != string(skills.Mgmt) {
		t.Errorf("outdated mgmt skill = %q, want it replaced", got)
	}
	if got := files["skills/rotor-planner/SKILL.md"]; got != "source" {
		t.Errorf("symlinked planner skill = %q, want it left alone", got)
	}
	for _, w := range []string{".claude/skills/rotor-mgmt/SKILL.md: updated", ".claude/skills/rotor-planner/SKILL.md: a symlink, left alone"} {
		if !strings.Contains(e.out.String(), w) {
			t.Errorf("init output lacks %q", w)
		}
	}

	// A missing skill is written; a current one isn't rewritten.
	if err := os.Remove(filepath.Join(e.root, ".claude/skills/rotor-planner")); err != nil {
		t.Fatal(err)
	}
	mgmt := filepath.Join(e.root, setup.SkillPath)
	old := time.Unix(1, 0)
	if err := os.Chtimes(mgmt, old, old); err != nil {
		t.Fatal(err)
	}
	e.out.Reset()
	e.init(t)
	if got := e.files(t)[setup.PlannerSkillPath]; got != string(skills.Planner) {
		t.Errorf("missing planner skill = %q, want it written", got)
	}
	if st, _ := os.Stat(mgmt); !st.ModTime().Equal(old) {
		t.Errorf("a current skill was rewritten")
	}

	// A second run changes nothing.
	before := e.files(t)
	planner := filepath.Join(e.root, setup.PlannerSkillPath)
	if err := os.Chtimes(planner, old, old); err != nil {
		t.Fatal(err)
	}
	e.out.Reset()
	e.init(t)
	if after := e.files(t); !maps.Equal(before, after) {
		t.Errorf("second init changed files")
	}
	for _, p := range []string{mgmt, planner} {
		if st, _ := os.Stat(p); !st.ModTime().Equal(old) {
			t.Errorf("second init rewrote %s", p)
		}
	}
	for _, w := range []string{".claude/skills/rotor-mgmt/SKILL.md: current", ".claude/skills/rotor-planner/SKILL.md: current"} {
		if !strings.Contains(e.out.String(), w) {
			t.Errorf("init output lacks %q", w)
		}
	}
}

// Skills a project committed before rotor generated them are replaced, and init prints the
// command that untracks them without running it.
func TestInitTrackedSkills(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	testutil.Git(t, e.root, "init", "-q")
	testutil.WriteFile(t, e.root, setup.SkillPath, "rotor feature ls")
	testutil.WriteFile(t, e.root, setup.PlannerSkillPath, string(skills.Planner))
	testutil.Git(t, e.root, "add", ".claude")
	in := &setup.Init{Root: e.root, Board: []string{board}, Core: e.core, App: e.app, Out: &e.out,
		Tracked: doctor.GitFiles(gitx.Git{})}
	if err := in.Run(t.Context()); err != nil {
		t.Fatalf("init: %v\n%s", err, e.out.String())
	}
	want := "git rm -r --cached .claude/skills/rotor-mgmt .claude/skills/rotor-planner"
	if !strings.Contains(e.out.String(), want) {
		t.Errorf("init output lacks %q:\n%s", want, e.out.String())
	}
	if got := e.files(t)[setup.SkillPath]; got != string(skills.Mgmt) {
		t.Errorf("tracked mgmt skill = %q, want it replaced", got)
	}
	// Still tracked: init staged nothing.
	if got := testutil.Git(t, e.root, "ls-files", ".claude/skills"); !strings.Contains(got, "rotor-mgmt") || !strings.Contains(got, "rotor-planner") {
		t.Errorf("tracked skills = %q, want both still tracked", got)
	}
	if got := testutil.Git(t, e.root, "diff", "--cached", "--name-status"); got != "A\t.claude/skills/rotor-mgmt/SKILL.md\nA\t.claude/skills/rotor-planner/SKILL.md" {
		t.Errorf("index = %q, want only the test's own adds", got)
	}

	// Untracked, init says nothing about it.
	testutil.Git(t, e.root, "rm", "-r", "-q", "-f", "--cached", ".claude/skills")
	e.out.Reset()
	if err := in.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.out.String(), "git rm") {
		t.Errorf("init warns about untracked skills:\n%s", e.out.String())
	}
}

func TestMissingIgnores(t *testing.T) {
	const settings, mgmt, planner, director = ".claude/settings.local.json", ".claude/skills/rotor-mgmt/", ".claude/skills/rotor-planner/", ".claude/skills/rotor-director/"
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"", []string{settings, mgmt, planner, director}},
		{settings + "\n" + mgmt + "\n" + planner + "\n" + director + "\n", nil},
		{"/.claude/settings.local.json\n.claude/skills/rotor-mgmt\n/.claude/skills/rotor-planner/\n.claude/skills/rotor-director", nil},
		{"rotor\n# .claude/settings.local.json\n" + mgmt, []string{settings, planner, director}},
		{home.LegacyState + "/\n" + home.LegacyJobs + "/\n", []string{settings, mgmt, planner, director}},
	} {
		if got := setup.MissingIgnores([]byte(tc.in)); !slices.Equal(got, tc.want) {
			t.Errorf("MissingIgnores(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

var commentedSetting = regexp.MustCompile(`(?m)^# ([a-z_]+ = .*)$`)

func TestDefaultConfigLoads(t *testing.T) {
	root := testutil.Mkdir(t, t.TempDir(), "My Project")
	project := config.Default(root).Project
	text := setup.DefaultConfig(project, nil)

	testutil.WriteFile(t, root, config.FileName, text)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatalf("default rotor.toml: %v\n%s", err, text)
	}
	want := config.Default(root)
	want.Path = cfg.Path
	if cfg.Project != want.Project || cfg.MergePolicy != want.MergePolicy || cfg.WorktreeDir() != want.WorktreeDir() ||
		!slices.Equal(cfg.Mgmt.Command, want.Mgmt.Command) || !slices.Equal(cfg.Worker.Command, want.Worker.Command) {
		t.Errorf("default rotor.toml = %+v, want the defaults %+v", cfg, want)
	}

	// Every commented setting is valid too, and shows the default.
	settings := commentedSetting.FindAllStringSubmatch(text, -1)
	if len(settings) < 9 {
		t.Fatalf("found %d commented settings, want every one", len(settings))
	}
	testutil.WriteFile(t, root, config.FileName, commentedSetting.ReplaceAllString(text, "$1"))
	un, err := config.Load(root)
	if err != nil {
		t.Fatalf("uncommented rotor.toml: %v", err)
	}
	if un.MaxWorkers != want.MaxWorkers || un.AdhocWeight != want.AdhocWeight || un.MaxAttempts != want.MaxAttempts || un.MergePolicy != want.MergePolicy ||
		un.WorktreeRoot != want.WorktreeRoot || !slices.Equal(un.Grader.Command, want.Grader.Command) ||
		!slices.Equal(un.Planner.Command, want.Planner.Command) ||
		!slices.Equal(un.Mgmt.Resume, want.Mgmt.Resume) || !slices.Equal(un.Planner.Resume, want.Planner.Resume) {
		t.Errorf("uncommented rotor.toml = %+v, want the defaults", un)
	}
	if !reflect.DeepEqual(un.Ship, want.Ship) || un.Ship.Enabled() {
		t.Errorf("uncommented ship = %+v, want the defaults %+v", un.Ship, want.Ship)
	}
	// The example [ship] block loads too, and turns ship on.
	shipHead, shipTail, ok := strings.Cut(text, "[ship]\n")
	shipBlock, shipRest, ok2 := strings.Cut(shipTail, "\n\n")
	if !ok || !ok2 {
		t.Fatalf("default rotor.toml has no [ship] block:\n%s", text)
	}
	testutil.WriteFile(t, root, config.FileName, shipHead+"[ship]\n"+strings.ReplaceAll(shipBlock, "#   ", "")+"\n\n"+shipRest)
	sh, err := config.Load(root)
	if err != nil {
		t.Fatalf("rotor.toml with the example [ship]: %v", err)
	}
	if !sh.Ship.Enabled() || !slices.Equal(sh.Ship.Build, []string{"just apk"}) || len(sh.Ship.Deliver) != 1 || !slices.Equal(sh.Ship.When, []string{"app/**"}) {
		t.Errorf("example ship = %+v", sh.Ship)
	}
	if !reflect.DeepEqual(un.Preview, want.Preview) || un.Preview.Enabled() {
		t.Errorf("uncommented preview = %+v, want the defaults %+v", un.Preview, want.Preview)
	}
	// The example [preview] block loads too, and turns previews on.
	pvHead, pvTail, ok := strings.Cut(text, "[preview]\n")
	pvBlock, pvRest, ok2 := strings.Cut(pvTail, "\n\n")
	if !ok || !ok2 {
		t.Fatalf("default rotor.toml has no [preview] block:\n%s", text)
	}
	testutil.WriteFile(t, root, config.FileName, pvHead+"[preview]\n"+strings.ReplaceAll(pvBlock, "#   ", "")+"\n\n"+pvRest)
	pv, err := config.Load(root)
	if err != nil {
		t.Fatalf("rotor.toml with the example [preview]: %v", err)
	}
	if p := pv.Preview; !p.Enabled() || !slices.Equal(p.Build, []string{"just apk-preview"}) || len(p.Deliver) != 1 || len(p.Teardown) != 1 || !slices.Equal(p.When, []string{"app/**"}) {
		t.Errorf("example preview = %+v", p)
	}
	if !reflect.DeepEqual(un.Director, want.Director) {
		t.Errorf("uncommented director = %+v, want the defaults %+v", un.Director, want.Director)
	}
	if !un.Review.Enabled || !un.Review.Isolate || un.MaxReviewRounds != 2 || len(un.Reviewers()) != 5 ||
		!slices.Equal(un.ReviewCommand(), want.Grader.Command) || !slices.Equal(un.JudgeCommand(), want.Grader.Command) {
		t.Errorf("uncommented review = %+v, max_review_rounds %d, %d reviewers; want the defaults", un.Review, un.MaxReviewRounds, len(un.Reviewers()))
	}
	if !cfg.Review.Enabled || cfg.MaxReviewRounds != 2 || len(cfg.Reviewers()) != 5 {
		t.Errorf("default review = %+v, max_review_rounds %d, %d reviewers", cfg.Review, cfg.MaxReviewRounds, len(cfg.Reviewers()))
	}
	// The example reviewer loads too, as a sixth, advisory one.
	head, tail, _ := strings.Cut(text, "# [[reviewer]]")
	example := head + "[[reviewer]]" + strings.ReplaceAll(tail, "#   ", "")
	testutil.WriteFile(t, root, config.FileName, example)
	ex, err := config.Load(root)
	if err != nil {
		t.Fatalf("rotor.toml with the example reviewer: %v", err)
	}
	if rs := ex.Reviewers(); len(rs) != 6 || rs[5].Name != "docs" || rs[5].Blocking || len(rs[5].Checks) != 2 || !slices.Equal(rs[5].When, []string{"internal/auth/**"}) {
		t.Errorf("example reviewers = %+v", rs)
	}
	if want.Setup != nil || want.Teardown != nil {
		t.Errorf("default setup = %q, teardown = %q; want none", want.Setup, want.Teardown)
	}
	if !slices.Equal(un.Setup, []string{"just worktree-setup"}) || !slices.Equal(un.Teardown, []string{"just worktree-teardown"}) {
		t.Errorf("uncommented setup = %q, teardown = %q; want the template's examples", un.Setup, un.Teardown)
	}
	for _, line := range []string{"\n# setup = [\"just worktree-setup\"]\n", "\n# teardown = [\"just worktree-teardown\"]\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("default rotor.toml lacks %q:\n%s", line, text)
		}
	}
	if !strings.Contains(text, "Best a different agent or model.\n[grader]\n# command = [\"claude\"]\n") ||
		!strings.Contains(text, `Or another agent, e.g. ["codex"].`) {
		t.Errorf("default rotor.toml doesn't show claude as the grader's default and codex as an alternative:\n%s", text)
	}
	if !strings.Contains(text, "rotor init --fresh runs command") {
		t.Errorf("default rotor.toml doesn't explain resume and --fresh:\n%s", text)
	}

	// With verify commands, verify is set and loads as given.
	verify := []string{"nix develop -c just lint", `sh -c "echo hi"`}
	text = setup.DefaultConfig(project, verify)
	if strings.Contains(text, "# verify =") {
		t.Errorf("verify still commented out:\n%s", text)
	}
	testutil.WriteFile(t, root, config.FileName, text)
	cfg, err = config.Load(root)
	if err != nil {
		t.Fatalf("rotor.toml with verify: %v\n%s", err, text)
	}
	if !slices.Equal(cfg.Verify, verify) {
		t.Errorf("Verify = %q, want %q", cfg.Verify, verify)
	}
}

var sessionExample = regexp.MustCompile(`(?m)^#   (command = \["claude", "--session-id", "\{session\}"\])$`)

// The default rotor.toml explains {session} and shows it on a claude worker and grader, as
// examples that load and are not taken for the defaults.
func TestDefaultConfigSession(t *testing.T) {
	root := t.TempDir()
	text := setup.DefaultConfig("proj", nil)
	if !strings.Contains(text, "{session} becomes a fresh UUID") || !strings.Contains(text, "other agent\n# CLIs may have no such flag") {
		t.Errorf("default rotor.toml doesn't explain {session}:\n%s", text)
	}
	examples := sessionExample.FindAllStringIndex(text, -1)
	worker, grader := strings.Index(text, "[worker]"), strings.Index(text, "[grader]")
	mgmt := strings.Index(text, "[mgmt]")
	if len(examples) != 2 || examples[0][0] < worker || examples[0][0] > grader || examples[1][0] < grader || examples[1][0] > mgmt {
		t.Fatalf("session examples at %v, want one under [worker] and one under [grader]", examples)
	}
	// Each example, put in place of its role's commented default, loads with the placeholder kept.
	for _, role := range []string{"worker", "grader"} {
		lines := strings.Split(text, "\n")
		in := ""
		for i, l := range lines {
			if strings.HasPrefix(l, "[") {
				in = strings.Trim(l, "[]")
			}
			if in == role && sessionExample.MatchString(l) {
				lines[i] = strings.TrimPrefix(l, "#   ")
			}
		}
		testutil.WriteFile(t, root, config.FileName, strings.Join(lines, "\n"))
		cfg, err := config.Load(root)
		if err != nil {
			t.Fatalf("%s example: %v", role, err)
		}
		got := map[string][]string{"worker": cfg.Worker.Command, "grader": cfg.Grader.Command}[role]
		if want := []string{"claude", "--session-id", config.SessionPlaceholder}; !slices.Equal(got, want) {
			t.Errorf("%s command = %q, want %q", role, got, want)
		}
	}
}

// tabNames returns the names of the project space's tabs, in order.
func (e *env) tabNames(t *testing.T) []string {
	t.Helper()
	st, err := app.LoadState(e.data)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := e.app.Layout().Space(st.SpaceID)
	if !ok {
		t.Fatalf("no space %q", st.SpaceID)
	}
	var names []string
	for _, tb := range s.Tabs {
		names = append(names, tb.Name)
	}
	return names
}

// arrange puts the space's tabs in the order of names, through the fake app.
func (e *env) arrange(t *testing.T, names ...string) {
	t.Helper()
	st, _ := app.LoadState(e.data)
	for i, name := range names {
		s, _ := e.app.Layout().Space(st.SpaceID)
		j := slices.IndexFunc(s.Tabs, func(tb app.Tab) bool { return tb.Name == name })
		if j < 0 {
			t.Fatalf("no tab %s in %+v", name, s.Tabs)
		}
		if err := e.app.MoveTab(t.Context(), s.Tabs[j].ID, i+1); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.tabNames(t); !slices.Equal(got[:len(names)], names) {
		t.Fatalf("arranged %v, want %v first", got, names)
	}
}

// addForeignTab adds a tab that isn't rotor's to the project space.
func (e *env) addForeignTab(t *testing.T, name string) {
	t.Helper()
	st, _ := app.LoadState(e.data)
	if _, err := e.app.NewTab(t.Context(), app.NewTab{Space: st.SpaceID, Name: name}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) moves() int {
	n := 0
	for _, c := range e.app.Calls() {
		if c.Command == "tab.move" {
			n++
		}
	}
	return n
}

var roleOrder = []string{hc.RoleMgmt, hc.RolePlanner, hc.RoleBoard}

func TestInitOrdersTabs(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	if got := e.tabNames(t); !slices.Equal(got, roleOrder) {
		t.Fatalf("fresh init tabs = %v, want %v", got, roleOrder)
	}
	if n := e.moves(); n != 0 {
		t.Errorf("fresh init moved %d tabs, want none: they open in order", n)
	}
}

// A re-run puts the role tabs back first, in order, whichever were replaced; other tabs follow.
func TestInitReordersTabs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *env)
	}{
		{"board exited", func(t *testing.T, e *env) {
			e.addForeignTab(t, "notes")
			if err := e.core.Finish(e.role(t, hc.RoleBoard).Address, 0); err != nil {
				t.Fatal(err)
			}
		}},
		{"board tab closed", func(t *testing.T, e *env) {
			e.addForeignTab(t, "notes")
			if err := e.app.CloseTab(t.Context(), e.role(t, hc.RoleBoard).Label(app.LabelTab)); err != nil {
				t.Fatal(err)
			}
		}},
		{"mgmt tab closed", func(t *testing.T, e *env) {
			if err := e.app.CloseTab(t.Context(), e.role(t, hc.RoleMgmt).Label(app.LabelTab)); err != nil {
				t.Fatal(err)
			}
		}},
		{"board, mgmt, planner", func(t *testing.T, e *env) {
			e.arrange(t, hc.RoleBoard, hc.RoleMgmt, hc.RolePlanner)
		}},
		{"foreign tab first", func(t *testing.T, e *env) {
			e.addForeignTab(t, "notes")
			e.arrange(t, "notes", hc.RolePlanner, hc.RoleBoard, hc.RoleMgmt)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.init(t)
			tc.setup(t, e)
			foreign := slices.DeleteFunc(e.tabNames(t), func(n string) bool { return slices.Contains(roleOrder, n) })
			e.init(t)
			want := append(slices.Clone(roleOrder), foreign...)
			if got := e.tabNames(t); !slices.Equal(got, want) {
				t.Errorf("tabs = %v, want %v", got, want)
			}
			for _, role := range roleOrder {
				term := e.role(t, role)
				if _, tb, ok := e.app.Layout().Tab(term.Label(app.LabelTab)); !ok || tb.Name != role {
					t.Errorf("%s labelled into tab %+v, %v", role, tb, ok)
				}
			}
		})
	}
}

func TestInitLeavesOrderedTabs(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	e.addForeignTab(t, "notes")
	before := e.moves()
	e.init(t)
	if n := e.moves() - before; n != 0 {
		t.Errorf("re-run with tabs in order moved %d tabs, want none", n)
	}
	if got, want := e.tabNames(t), append(slices.Clone(roleOrder), "notes"); !slices.Equal(got, want) {
		t.Errorf("tabs = %v, want %v", got, want)
	}
}

// An app older than tab.move can't reorder: init says so and succeeds.
func TestInitOldAppCannotOrderTabs(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	e.arrange(t, hc.RoleBoard, hc.RoleMgmt, hc.RolePlanner)
	e.app.SetNoTabMove(true)
	e.out.Reset()
	e.init(t)
	if got, want := e.tabNames(t), []string{hc.RoleBoard, hc.RoleMgmt, hc.RolePlanner}; !slices.Equal(got, want) {
		t.Errorf("tabs = %v, want %v left as they were", got, want)
	}
	var notices []string
	for line := range strings.SplitSeq(e.out.String(), "\n") {
		if strings.Contains(line, "too old") {
			notices = append(notices, line)
		}
	}
	if len(notices) != 1 {
		t.Errorf("want one line saying the app is too old to order the tabs, got %q in:\n%s", notices, e.out.String())
	}
}

// Any other refusal of tab.move fails init.
func TestInitMoveTabFailure(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	e.arrange(t, hc.RoleBoard, hc.RoleMgmt, hc.RolePlanner)
	e.app.Fail("tab.move", &app.Error{Command: "tab.move", Message: "window busy"})
	in := &setup.Init{Root: e.root, Board: []string{board}, Core: e.core, App: e.app}
	if err := in.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "window busy") {
		t.Fatalf("init = %v, want the tab.move failure", err)
	}
}

func TestInitHeadlessDoesNotOrderTabs(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	e.init(t)
	e.init(t)
	if n := e.moves(); n != 0 {
		t.Errorf("headless init called tab.move %d times", n)
	}
}

// openSpace opens a space in the fake app with tabs tabs, the first showing a shell in the core, and
// returns the space and that shell's address: the space and terminal a person runs init from.
func (e *env) openSpace(t *testing.T, folder string, tabs int) (string, string) {
	t.Helper()
	cr, err := e.app.NewSpace(t.Context(), app.NewSpace{Name: "scratch", Folder: folder, Tab: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < tabs; i++ {
		if _, err := e.app.NewTab(t.Context(), app.NewTab{Space: cr.Space, Name: "more"}); err != nil {
			t.Fatal(err)
		}
	}
	return cr.Space, cr.Terminal
}

func (e *env) count(command string) int {
	n := 0
	for _, c := range e.app.Calls() {
		if c.Command == command {
			n++
		}
	}
	return n
}

func TestInitAdoptsSingleTabSpace(t *testing.T) {
	for _, folder := range []string{"root", ""} {
		t.Run("folder "+folder, func(t *testing.T) {
			e := newEnv(t)
			if folder == "root" {
				folder = e.root
			}
			space, self := e.openSpace(t, folder, 1)
			before := e.count("space.new")
			e.initFrom(t, self)
			if n := e.count("space.new") - before; n != 0 {
				t.Errorf("init made %d spaces, want it to use the current one", n)
			}
			st, _ := app.LoadState(e.data)
			if st.SpaceID != space {
				t.Fatalf("app.json space = %q, want the current space %q", st.SpaceID, space)
			}
			if !strings.Contains(e.out.String(), "space scratch: using the current space "+space) {
				t.Errorf("output doesn't say it uses the current space:\n%s", e.out.String())
			}
			if got, want := e.tabNames(t), append(slices.Clone(roleOrder), "shell"); !slices.Equal(got, want) {
				t.Errorf("tabs = %v, want %v", got, want)
			}
			if _, tb, ok := e.app.Layout().FindTerminal(self); !ok || tb.Name != "shell" {
				t.Errorf("init's own tab = %+v, %v; want it still open", tb, ok)
			}
			if s, _ := e.app.Layout().Space(space); s.Name != "scratch" {
				t.Errorf("space renamed to %q", s.Name)
			}
			// And a second run changes nothing.
			n := len(e.mutations())
			e.initFrom(t, self)
			if got := e.mutations()[n:]; len(got) > 0 {
				t.Errorf("second run made changes: %v", got)
			}
		})
	}
}

// Init makes a new space unless it runs in an adoptable one.
func TestInitCreatesSpaceUnlessAdoptable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		folder func(e *env) string
		tabs   int
		self   bool
	}{
		{"two tabs", func(e *env) string { return e.root }, 2, true},
		{"other folder", func(*env) string { return "/elsewhere" }, 1, true},
		{"outside herdr", func(e *env) string { return e.root }, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			space, self := e.openSpace(t, tc.folder(e), tc.tabs)
			if !tc.self {
				self = ""
			}
			before := e.count("space.new")
			e.initFrom(t, self)
			if n := e.count("space.new") - before; n != 1 {
				t.Errorf("init made %d spaces, want 1", n)
			}
			st, _ := app.LoadState(e.data)
			if st.SpaceID == "" || st.SpaceID == space {
				t.Errorf("app.json space = %q, want a new one (not %q)", st.SpaceID, space)
			}
			if s, ok := e.app.Layout().Space(space); !ok || len(s.Tabs) != tc.tabs {
				t.Errorf("current space = %+v, %v; want it left alone", s, ok)
			}
		})
	}
}

// A recorded space that is still open wins over a single-tab current space.
func TestInitPrefersRecordedSpace(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	st, _ := app.LoadState(e.data)
	space, self := e.openSpace(t, e.root, 1)
	n := len(e.mutations())
	e.initFrom(t, self)
	if got := e.mutations()[n:]; len(got) > 0 {
		t.Errorf("init made changes: %v", got)
	}
	if now, _ := app.LoadState(e.data); now.SpaceID != st.SpaceID {
		t.Errorf("app.json space = %q, want the recorded %q", now.SpaceID, st.SpaceID)
	}
	if s, _ := e.app.Layout().Space(space); len(s.Tabs) != 1 {
		t.Errorf("current space has %d tabs, want 1", len(s.Tabs))
	}
}

// verifyInit runs a headless init with just on PATH or not and the justfile's recipes (nil: no
// justfile), and returns the loaded config and init's output.
func verifyInit(t *testing.T, e *env, just bool, recipes []string) (config.Config, string) {
	t.Helper()
	e.app.SetUnavailable(true)
	in := &setup.Init{Root: e.root, Board: []string{board}, Core: e.core, App: e.app, Out: &e.out,
		LookPath: func(p string) (string, error) {
			if p == "just" && !just {
				return "", errors.New("not found")
			}
			return "/usr/bin/" + p, nil
		},
		Recipes: func(_ context.Context, dir string, nix bool) ([]string, error) {
			if dir != e.root {
				t.Errorf("recipes listed in %s, want %s", dir, e.root)
			}
			if nix == just {
				t.Errorf("recipes listed with nix = %v while just on PATH = %v", nix, just)
			}
			if recipes == nil {
				return nil, errors.New("error: No justfile found")
			}
			return recipes, nil
		},
	}
	if err := in.Run(t.Context()); err != nil {
		t.Fatalf("init: %v\n%s", err, e.out.String())
	}
	t.Log("\n" + e.out.String())
	cfg, err := config.Load(e.root)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, e.out.String()
}

func TestInitSetsVerify(t *testing.T) {
	for _, tc := range []struct {
		name    string
		just    bool
		flake   bool
		recipes []string
		want    []string
	}{
		{"lint and test", true, false, []string{"build", "test", "lint"}, []string{"just lint", "just test"}},
		{"only test", true, false, []string{"test"}, []string{"just test"}},
		{"through nix", false, true, []string{"lint", "test"}, []string{"nix develop -c just lint", "nix develop -c just test"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.flake {
				testutil.WriteFile(t, e.root, "flake.nix", "{}")
			}
			cfg, out := verifyInit(t, e, tc.just, tc.recipes)
			if !slices.Equal(cfg.Verify, tc.want) {
				t.Errorf("Verify = %q, want %q", cfg.Verify, tc.want)
			}
			if !strings.Contains(out, "verify set to "+strings.Join(tc.want, ", ")) {
				t.Errorf("output doesn't say verify was set:\n%s", out)
			}
		})
	}
}

func TestInitLeavesVerifyUnset(t *testing.T) {
	for _, tc := range []struct {
		name    string
		just    bool
		recipes []string
	}{
		{"no justfile", true, nil},
		{"no lint or test recipe", true, []string{"build"}},
		{"no just and no flake", false, []string{"lint"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			cfg, out := verifyInit(t, e, tc.just, tc.recipes)
			if len(cfg.Verify) != 0 {
				t.Errorf("Verify = %q, want none", cfg.Verify)
			}
			if !strings.Contains(e.files(t)[config.FileName], `# verify = ["just lint", "just test"]`) {
				t.Errorf("rotor.toml lacks the commented verify line")
			}
			if !strings.Contains(out, "will skip verification") || !strings.Contains(out, "set verify in rotor.toml") {
				t.Errorf("output doesn't warn that verify will be skipped:\n%s", out)
			}
		})
	}
}

func TestInitWarnsOnBrokenVerify(t *testing.T) {
	e := newEnv(t)
	toml := "verify = [\"just lint\"]\n"
	testutil.WriteFile(t, e.root, config.FileName, toml)
	_, out := verifyInit(t, e, true, []string{"test"})
	if got := e.files(t)[config.FileName]; got != toml {
		t.Errorf("rotor.toml changed: %q", got)
	}
	if !strings.Contains(out, "FAIL: verify:") || !strings.Contains(out, "no lint recipe") || !strings.Contains(out, "fix:") {
		t.Errorf("output doesn't warn about the broken verify:\n%s", out)
	}
}

func TestInitQuietOnWorkingVerify(t *testing.T) {
	e := newEnv(t)
	testutil.WriteFile(t, e.root, config.FileName, "verify = [\"just lint\"]\n")
	_, out := verifyInit(t, e, true, []string{"lint"})
	if strings.Contains(out, "verify") {
		t.Errorf("output mentions verify for a working one:\n%s", out)
	}
}

// TestInitMultiRepo: init run in a project's second repo writes that repo's rotor.toml without the
// project key, starts the roles in the primary repo and gives them access to the other repo.
func TestInitMultiRepo(t *testing.T) {
	e := newEnv(t)
	web := testutil.Mkdir(t, t.TempDir(), "web")
	projects, err := config.ProjectsDir()
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Join(projects, "home"), config.ProjectFileName,
		"[[repo]]\nname = \"api\"\npath = \""+e.root+"\"\n[[repo]]\nname = \"web\"\npath = \""+web+"\"\n")
	e.app.SetUnavailable(true)
	in := &setup.Init{Root: web, Board: []string{board}, Core: e.core, App: e.app, Out: &e.out}
	if err := in.Run(t.Context()); err != nil {
		t.Fatalf("init: %v\n%s", err, e.out.String())
	}
	t.Log("\n" + e.out.String())
	toml, err := os.ReadFile(filepath.Join(web, config.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.out.String(), "ignored") {
		t.Errorf("init's own rotor.toml warned of ignored keys:\n%s", e.out.String())
	}
	if regexp.MustCompile(`(?m)^project = `).Match(toml) {
		t.Errorf("web's rotor.toml sets project:\n%s", toml)
	}
	if _, err := os.Stat(filepath.Join(e.root, config.FileName)); !os.IsNotExist(err) {
		t.Errorf("init wrote the primary's rotor.toml: %v", err)
	}
	for _, role := range []string{hc.RoleMgmt, hc.RolePlanner, hc.RoleBoard} {
		if term := e.role(t, role); !config.SamePath(term.Cwd, e.root) {
			t.Errorf("%s runs in %s, want the primary repo %s", role, term.Cwd, e.root)
		}
	}
	settings, err := os.ReadFile(filepath.Join(e.root, setup.SettingsPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{e.data, web} {
		if !strings.Contains(string(settings), dir) {
			t.Errorf("settings don't list %s:\n%s", dir, settings)
		}
	}
	if _, err := os.Stat(filepath.Join(web, setup.SettingsPath)); !os.IsNotExist(err) {
		t.Errorf("init wrote web's settings: %v", err)
	}
}
