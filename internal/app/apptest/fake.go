// Package apptest provides an in-memory app.App for tests.
package apptest

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/Charg/rotor/internal/app"
)

// Call records one app command and its arguments.
type Call struct {
	Command string
	Args    any
}

// Fake is an in-memory desktop app. It hands out ids sp1, tb1, p1 and terminal addresses from
// NewTerminal (default app-t1, app-t2, ...), keeps the layout consistent, and records every call.
// SetUnavailable makes every call fail with app.ErrUnavailable, as with no window open. Like the
// real CLI, a call on a done context fails with the context's error and does nothing.
type Fake struct {
	mu          sync.Mutex
	layout      app.Layout
	unavailable bool
	n           int
	calls       []Call
	focused     []string
	failures    map[string]error
	noTabMove   bool

	// NewTerminal returns the core address for a terminal the app starts. Tests wiring the fake to
	// an hctest.Fake can start one there. It runs under the fake's lock: don't call back into it.
	NewTerminal func(folder string, argv []string) string
}

var _ app.App = (*Fake)(nil)

// New returns a fake with an open, empty window.
func New() *Fake { return &Fake{failures: map[string]error{}} }

// SetUnavailable closes (true) or opens (false) the window.
func (f *Fake) SetUnavailable(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unavailable = v
}

// SetNoTabMove makes the fake behave like an app older than tab.move (true): MoveTab fails with
// an *app.Error that app.IsUnknownCommand reports, and moves nothing.
func (f *Fake) SetNoTabMove(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noTabMove = v
}

// Fail makes command (e.g. "tab.new") fail with err until Fail(command, nil).
func (f *Fake) Fail(command string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failures, command)
		return
	}
	f.failures[command] = err
}

// Calls returns every call so far, in order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Layout returns the current layout (what List would return).
func (f *Fake) Layout() app.Layout {
	f.mu.Lock()
	defer f.mu.Unlock()
	return clone(f.layout)
}

// AddTerminal shows a core terminal in a tab, as the app does for one labelled with herdr.space
// and herdr.tab.
func (f *Fake) AddTerminal(tabID, addr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tab(tabID)
	if t == nil {
		return &app.Error{Command: "adopt", Message: "no tab " + tabID}
	}
	f.n++
	t.Terminals = append(t.Terminals, app.Pane{Terminal: addr, Pane: fmt.Sprintf("p%d", f.n)})
	return nil
}

func (f *Fake) begin(command string, args any) error {
	f.calls = append(f.calls, Call{Command: command, Args: args})
	if f.unavailable {
		return fmt.Errorf("%w: no Herdr window", app.ErrUnavailable)
	}
	return f.failures[command]
}

func (f *Fake) newPane(folder string, argv []string) app.Pane {
	f.n++
	addr := fmt.Sprintf("app-t%d", f.n)
	if f.NewTerminal != nil {
		addr = f.NewTerminal(folder, argv)
	}
	return app.Pane{Terminal: addr, Pane: fmt.Sprintf("p%d", f.n)}
}

func (f *Fake) space(id string) *app.Space {
	for i := range f.layout.Spaces {
		if f.layout.Spaces[i].ID == id {
			return &f.layout.Spaces[i]
		}
	}
	return nil
}

func (f *Fake) tab(id string) *app.Tab {
	for i := range f.layout.Spaces {
		s := &f.layout.Spaces[i]
		for j := range s.Tabs {
			if s.Tabs[j].ID == id {
				return &s.Tabs[j]
			}
		}
	}
	return nil
}

// List returns the layout.
func (f *Fake) List(ctx context.Context) (app.Layout, error) {
	if err := ctx.Err(); err != nil {
		return app.Layout{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("ls", nil); err != nil {
		return app.Layout{}, err
	}
	return clone(f.layout), nil
}

// NewSpace adds a space with one tab and terminal.
func (f *Fake) NewSpace(ctx context.Context, p app.NewSpace) (app.Created, error) {
	if err := ctx.Err(); err != nil {
		return app.Created{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("space.new", p); err != nil {
		return app.Created{}, err
	}
	f.n++
	s := app.Space{ID: fmt.Sprintf("sp%d", f.n), Name: p.Name, Folder: p.Folder}
	f.n++
	t := app.Tab{ID: fmt.Sprintf("tb%d", f.n), Name: p.Tab}
	pane := f.newPane(p.Folder, p.Argv)
	t.Terminals = []app.Pane{pane}
	s.Tabs = []app.Tab{t}
	f.layout.Spaces = append(f.layout.Spaces, s)
	return app.Created{Space: s.ID, Tab: t.ID, Pane: pane.Pane, Terminal: pane.Terminal}, nil
}

// RenameSpace renames a space.
func (f *Fake) RenameSpace(ctx context.Context, id, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("space.rename", map[string]string{"id": id, "name": name}); err != nil {
		return err
	}
	s := f.space(id)
	if s == nil {
		return &app.Error{Command: "space.rename", Message: "no space " + id}
	}
	s.Name = name
	return nil
}

// NewTab adds a tab with one terminal to a space.
func (f *Fake) NewTab(ctx context.Context, p app.NewTab) (app.Created, error) {
	if err := ctx.Err(); err != nil {
		return app.Created{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.new", p); err != nil {
		return app.Created{}, err
	}
	s := f.space(p.Space)
	if s == nil {
		return app.Created{}, &app.Error{Command: "tab.new", Message: "no space " + p.Space}
	}
	f.n++
	t := app.Tab{ID: fmt.Sprintf("tb%d", f.n), Name: p.Name}
	pane := f.newPane(p.Folder, p.Argv)
	t.Terminals = []app.Pane{pane}
	s.Tabs = append(s.Tabs, t)
	return app.Created{Space: s.ID, Tab: t.ID, Pane: pane.Pane, Terminal: pane.Terminal}, nil
}

// RenameTab renames a tab.
func (f *Fake) RenameTab(ctx context.Context, id, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.rename", map[string]string{"id": id, "name": name}); err != nil {
		return err
	}
	t := f.tab(id)
	if t == nil {
		return &app.Error{Command: "tab.rename", Message: "no tab " + id}
	}
	t.Name = name
	return nil
}

// CloseTab removes a tab; closing a space's last tab removes the space, as in the app.
func (f *Fake) CloseTab(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.close", id); err != nil {
		return err
	}
	for i := range f.layout.Spaces {
		s := &f.layout.Spaces[i]
		for j := range s.Tabs {
			if s.Tabs[j].ID != id {
				continue
			}
			s.Tabs = slices.Delete(s.Tabs, j, j+1)
			if len(s.Tabs) == 0 {
				f.layout.Spaces = slices.Delete(f.layout.Spaces, i, i+1)
			}
			return nil
		}
	}
	return &app.Error{Command: "tab.close", Message: "no tab " + id}
}

// MoveTab moves a tab to position index (1 = first) among its space's tabs.
func (f *Fake) MoveTab(ctx context.Context, id string, index int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.move", map[string]any{"id": id, "index": index}); err != nil {
		return err
	}
	if f.noTabMove {
		return &app.Error{Command: "tab.move", Message: `unknown command "tab.move"`}
	}
	for i := range f.layout.Spaces {
		s := &f.layout.Spaces[i]
		for j := range s.Tabs {
			if s.Tabs[j].ID != id {
				continue
			}
			if index < 1 || index > len(s.Tabs) {
				return &app.Error{Command: "tab.move", Message: fmt.Sprintf("index %d out of range 1..%d", index, len(s.Tabs))}
			}
			t := s.Tabs[j]
			s.Tabs = slices.Insert(slices.Delete(s.Tabs, j, j+1), index-1, t)
			return nil
		}
	}
	return &app.Error{Command: "tab.move", Message: "no tab " + id}
}

// FocusAgent records the focus.
func (f *Fake) FocusAgent(ctx context.Context, terminal string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("agent.focus", terminal); err != nil {
		return err
	}
	f.focused = append(f.focused, terminal)
	return nil
}

// Focused returns the terminals focused so far, in order.
func (f *Fake) Focused() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.focused)
}

func clone(l app.Layout) app.Layout {
	out := app.Layout{Spaces: make([]app.Space, len(l.Spaces))}
	for i, s := range l.Spaces {
		s.Tabs = slices.Clone(s.Tabs)
		for j := range s.Tabs {
			s.Tabs[j].Terminals = slices.Clone(s.Tabs[j].Terminals)
		}
		out.Spaces[i] = s
	}
	return out
}
