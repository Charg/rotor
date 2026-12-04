package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
)

// fakes returns an app with one space (sp*) whose tabs start their shells in core, as herdr does.
func fakes(t *testing.T) (*apptest.Fake, *hctest.Fake, string) {
	t.Helper()
	core, a := hctest.New(), apptest.New()
	a.NewTerminal = func(folder string, argv []string) string {
		term, err := core.Run(context.Background(), hc.RunParams{Argv: argv, Cwd: folder})
		if err != nil {
			return "shell-not-started"
		}
		return term.Address
	}
	// The app shows a terminal labelled into one of its tabs there.
	core.After("terminal.run", func(c hctest.Call) { adopt(t, a, core, c) })
	cr, err := a.NewSpace(t.Context(), app.NewSpace{Name: "home", Tab: "mgmt"})
	if err != nil {
		t.Fatal(err)
	}
	return a, core, cr.Space
}

// adopt shows the terminal a terminal.run call made in the tab it is labelled with.
func adopt(t *testing.T, a *apptest.Fake, core *hctest.Fake, c hctest.Call) {
	p := c.Params.(hc.RunParams)
	tab := p.Labels[app.LabelTab]
	if tab == "" {
		return
	}
	ts, _ := core.List(context.Background(), hc.ListParams{Labels: p.Labels})
	for _, term := range ts {
		if err := a.AddTerminal(tab, term.Address); err != nil {
			t.Errorf("adopt: %v", err)
		}
	}
}

func params() hc.RunParams {
	return hc.RunParams{Argv: []string{"claude"}, Cwd: "/src/home", Name: "home-00001-04",
		Env: map[string]string{"X": "1"}, Labels: map[string]string{"rotor.role": "worker"}}
}

// all returns every terminal in the core, finished too.
func all(t *testing.T, core *hctest.Fake) []hc.Terminal {
	t.Helper()
	ts, err := core.List(t.Context(), hc.ListParams{All: true})
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func tabCount(a *apptest.Fake, space string) int {
	s, _ := a.Layout().Space(space)
	return len(s.Tabs)
}

func TestOpenTerminalTab(t *testing.T) {
	a, core, space := fakes(t)
	before := all(t, core) // the space's own shell
	p := params()
	term, tab, err := app.OpenTerminalTab(t.Context(), a, core, space, "t-04", p)
	if err != nil {
		t.Fatal(err)
	}
	if tab.ID == "" || tab.Name != "t-04" || len(tab.Terminals) != 1 || tab.Terminals[0].Terminal != term.Address || tab.Terminals[0].Pane == "" {
		t.Errorf("tab = %+v", tab)
	}
	if s, tb, ok := a.Layout().Tab(tab.ID); !ok || s.ID != space || tb.Name != "t-04" {
		t.Errorf("tab %s not in space %s: %+v", tab.ID, space, a.Layout())
	}
	got, err := core.Get(t.Context(), term.Address)
	if err != nil {
		t.Fatal(err)
	}
	if got.Label(app.LabelSpace) != space || got.Label(app.LabelTab) != tab.ID || got.Label("rotor.role") != "worker" ||
		got.Name != p.Name || got.Cwd != p.Cwd || got.Argv[0] != "claude" {
		t.Errorf("terminal = %+v", got)
	}
	if len(p.Labels) != 1 {
		t.Errorf("caller's labels changed: %v", p.Labels)
	}
	// Only the new terminal was added: the tab's shell is gone.
	if n := len(all(t, core)); n != len(before)+1 {
		t.Errorf("core has %d terminals, want %d", n, len(before)+1)
	}
	if runs := core.CallsTo("terminal.run"); runs[len(runs)-1].(hc.RunParams).Env["X"] != "1" {
		t.Errorf("env not passed: %+v", runs[len(runs)-1])
	}

	if err := app.CloseTerminalTab(t.Context(), a, core, term.Address, tab.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := a.Layout().Tab(tab.ID); ok {
		t.Error("tab still open after CloseTerminalTab")
	}
	if _, err := core.Get(t.Context(), term.Address); !hc.IsKind(err, hc.KindNotFound) {
		t.Errorf("terminal still in the core: %v", err)
	}
	// Closing again is fine.
	if err := app.CloseTerminalTab(t.Context(), a, core, term.Address, tab.ID); err != nil {
		t.Errorf("second close: %v", err)
	}
}

func TestOpenTerminalTabHeadless(t *testing.T) {
	for name, setup := range map[string]func(*apptest.Fake) (app.App, string){
		"no space":        func(a *apptest.Fake) (app.App, string) { return a, "" },
		"no app":          func(*apptest.Fake) (app.App, string) { return nil, "sp1" },
		"app unavailable": func(a *apptest.Fake) (app.App, string) { a.SetUnavailable(true); return a, "sp1" },
	} {
		t.Run(name, func(t *testing.T) {
			core, fa := hctest.New(), apptest.New()
			a, space := setup(fa)
			term, tab, err := app.OpenTerminalTab(t.Context(), a, core, space, "t-04", params())
			if err != nil {
				t.Fatal(err)
			}
			if tab.ID != "" || term.Label(app.LabelSpace) != "" || term.Label(app.LabelTab) != "" {
				t.Errorf("headless open = %+v, %+v", term, tab)
			}
			if err := app.CloseTerminalTab(t.Context(), a, core, term.Address, ""); err != nil {
				t.Fatal(err)
			}
			if n := len(all(t, core)); n != 0 {
				t.Errorf("core has %d terminals after close", n)
			}
			for _, c := range fa.Calls() {
				if c.Command != "tab.new" && c.Command != "ls" {
					t.Errorf("unexpected app call %s", c.Command)
				}
			}
		})
	}
}

func TestOpenTerminalTabRollback(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name string
		fail func(a *apptest.Fake, core *hctest.Fake)
	}{
		{"tab.new fails", func(a *apptest.Fake, _ *hctest.Fake) { a.Fail("tab.new", boom) }},
		{"run fails", func(_ *apptest.Fake, core *hctest.Fake) {
			core.Fail("terminal.run", hctest.ErrorKind("terminal.run", hc.KindNameTaken, "taken"))
		}},
		{"the app never shows the terminal", func(_ *apptest.Fake, core *hctest.Fake) {
			core.After("terminal.run", nil)
		}},
		{"removing the shell fails", func(_ *apptest.Fake, core *hctest.Fake) {
			core.Fail("terminal.rm", hctest.ErrorKind("terminal.rm", hc.KindUnavailable, "busy"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, core, space := fakes(t)
			tabs := tabCount(a, space)
			live, _ := core.List(t.Context(), hc.ListParams{})
			tc.fail(a, core)
			_, _, err := app.OpenTerminalTab(t.Context(), a, core, space, "t-04", params(),
				app.ShowTimeout(50*time.Millisecond), app.ShowPoll(time.Millisecond))
			if err == nil {
				t.Fatal("want an error")
			}
			if n := tabCount(a, space); n != tabs {
				t.Errorf("space has %d tabs, want %d", n, tabs)
			}
			// Nothing it started is still running.
			if now, _ := core.List(t.Context(), hc.ListParams{}); len(now) != len(live) {
				t.Errorf("live terminals = %+v, want %d", now, len(live))
			}
		})
	}
}

// Quitting rotor while the app is yet to show the new terminal cancels the launch: the rollback
// still removes the terminal and the tab, on a context of its own, and the error names the
// cancellation.
func TestOpenTerminalTabCancelledRollsBack(t *testing.T) {
	a, core, space := fakes(t)
	tabs := tabCount(a, space)
	live, _ := core.List(t.Context(), hc.ListParams{})
	core.After("terminal.run", nil) // the app never shows it
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(30*time.Millisecond, cancel)
	_, _, err := app.OpenTerminalTab(ctx, a, core, space, "t-04", params(),
		app.ShowTimeout(10*time.Second), app.ShowPoll(time.Millisecond))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
	if n := tabCount(a, space); n != tabs {
		t.Errorf("space has %d tabs, want %d", n, tabs)
	}
	if now, _ := core.List(t.Context(), hc.ListParams{All: true}); len(now) != len(live) {
		t.Errorf("terminals = %+v, want %d", now, len(live))
	}
}

// hangingCore is a core whose kill never answers.
type hangingCore struct{ *hctest.Fake }

func (h hangingCore) Kill(ctx context.Context, _ string) (hc.Terminal, error) {
	<-ctx.Done()
	return hc.Terminal{}, ctx.Err()
}

// A rollback against a core that never answers gives up after RollbackTimeout.
func TestRollbackGivesUp(t *testing.T) {
	defer func(d time.Duration) { app.RollbackTimeout = d }(app.RollbackTimeout)
	app.RollbackTimeout = 50 * time.Millisecond
	a, core, space := fakes(t)
	core.After("terminal.run", nil)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	start := time.Now()
	_, _, err := app.OpenTerminalTab(ctx, a, hangingCore{core}, space, "t-04", params(),
		app.ShowTimeout(10*time.Second), app.ShowPoll(time.Millisecond))
	if !errors.Is(err, context.Canceled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the cancellation and the rollback's timeout", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("rollback took %s", took)
	}
}

// A command that exits before the app shows it in its tab still ran: the open succeeds with the
// tab, its shell is removed, and CloseTerminalTab closes the tab.
func TestOpenTerminalTabExitsBeforeShown(t *testing.T) {
	a, core, space := fakes(t)
	tabs := tabCount(a, space)
	before := all(t, core)
	core.After("terminal.run", func(c hctest.Call) {
		p := c.Params.(hc.RunParams)
		if p.Labels[app.LabelTab] == "" {
			return
		}
		ts, _ := core.List(context.Background(), hc.ListParams{Labels: p.Labels})
		for _, term := range ts {
			if err := core.Finish(term.Address, 1); err != nil {
				t.Errorf("finish: %v", err)
			}
		}
	})
	term, tab, err := app.OpenTerminalTab(t.Context(), a, core, space, "t-04", params(),
		app.ShowTimeout(time.Second), app.ShowPoll(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if term.Address == "" || tab.ID == "" || tab.Name != "t-04" {
		t.Errorf("open = %+v, %+v", term, tab)
	}
	// Only the exited terminal was added: the tab's shell is gone.
	if n := len(all(t, core)); n != len(before)+1 {
		t.Errorf("core has %d terminals, want %d", n, len(before)+1)
	}
	if err := app.CloseTerminalTab(t.Context(), a, core, term.Address, tab.ID); err != nil {
		t.Fatal(err)
	}
	if n := tabCount(a, space); n != tabs {
		t.Errorf("space has %d tabs, want %d", n, tabs)
	}
	if n := len(all(t, core)); n != len(before) {
		t.Errorf("core has %d terminals after close, want %d", n, len(before))
	}
}
