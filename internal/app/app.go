// Package app drives the herdr desktop app (herdr-app), which shows core terminals grouped into
// spaces and tabs. The app is optional: without a window every call fails with ErrUnavailable and
// rotor runs headless.
//
// rotor talks to it through its CLI (`herdr-app do <command> '<json>'`, `herdr-app ls`), the
// app's documented scripting interface.
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
)

// Labels the app reads to place a core terminal: a terminal carrying both shows up in that space
// and tab.
const (
	LabelSpace = "herdr.space"
	LabelTab   = "herdr.tab"
)

// ErrUnavailable means there is no app to talk to: herdr-app isn't installed or no window is open.
// Callers treat it as "headless", not as a failure.
var ErrUnavailable = errors.New("herdr app is not available")

// App is the part of the desktop app rotor uses. *CLI implements it with the herdr-app CLI and
// apptest.Fake in memory.
type App interface {
	// List returns the window's spaces, tabs and terminals.
	List(ctx context.Context) (Layout, error)
	// NewSpace makes a space with one tab and terminal. Created.Space and Created.Tab are set.
	NewSpace(ctx context.Context, p NewSpace) (Created, error)
	RenameSpace(ctx context.Context, id, name string) error
	// NewTab makes a tab with one terminal in a space. Created.Tab is set.
	NewTab(ctx context.Context, p NewTab) (Created, error)
	RenameTab(ctx context.Context, id, name string) error
	// CloseTab closes a tab and ends its terminals.
	CloseTab(ctx context.Context, id string) error
	// MoveTab moves a tab to a position in its space (1 = first). An app older than tab.move
	// refuses it with an error IsUnknownCommand reports.
	MoveTab(ctx context.Context, id string, index int) error
	// FocusAgent shows a terminal in the window.
	FocusAgent(ctx context.Context, terminal string) error
}

// Layout is what the window shows.
type Layout struct {
	Spaces []Space `json:"spaces"`
}

// Space is a place to work, on one machine.
type Space struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Folder string `json:"folder,omitempty"`
	// Machine is the space's machine, or "" for this computer.
	Machine string `json:"machine,omitempty"`
	Active  bool   `json:"active,omitempty"`
	Tabs    []Tab  `json:"tabs"`
}

// Tab is a piece of work in a space: its terminals.
type Tab struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Active    bool   `json:"active,omitempty"`
	Settled   bool   `json:"settled,omitempty"`
	Terminals []Pane `json:"terminals"`
}

// Pane is a terminal on screen.
type Pane struct {
	// Terminal is the core address (t7).
	Terminal string `json:"terminal"`
	Pane     string `json:"pane"`
	// App and Status are set for agents ("claude-code", "working").
	App    string `json:"app,omitempty"`
	Status string `json:"status,omitempty"`
}

// Space returns the space with id.
func (l Layout) Space(id string) (Space, bool) {
	for _, s := range l.Spaces {
		if s.ID == id {
			return s, true
		}
	}
	return Space{}, false
}

// Tab returns the tab with id and the space holding it.
func (l Layout) Tab(id string) (Space, Tab, bool) {
	for _, s := range l.Spaces {
		for _, t := range s.Tabs {
			if t.ID == id {
				return s, t, true
			}
		}
	}
	return Space{}, Tab{}, false
}

// FindTerminal returns the space and tab showing a terminal address.
func (l Layout) FindTerminal(addr string) (Space, Tab, bool) {
	for _, s := range l.Spaces {
		for _, t := range s.Tabs {
			for _, p := range t.Terminals {
				if p.Terminal == addr {
					return s, t, true
				}
			}
		}
	}
	return Space{}, Tab{}, false
}

// NewSpace are the arguments of space.new.
type NewSpace struct {
	Name   string `json:"name,omitempty"`
	Folder string `json:"folder,omitempty"`
	// Tab names the space's first tab.
	Tab string `json:"tab,omitempty"`
	// Argv runs a program in the first terminal instead of a shell.
	Argv []string `json:"argv,omitempty"`
	// Focus new(false) keeps the person where they are. nil uses the app's default (show it).
	Focus *bool `json:"focus,omitempty"`
}

// NewTab are the arguments of tab.new.
type NewTab struct {
	Space  string   `json:"space,omitempty"`
	Name   string   `json:"name,omitempty"`
	Folder string   `json:"folder,omitempty"`
	Argv   []string `json:"argv,omitempty"`
	Focus  *bool    `json:"focus,omitempty"`
}

// Created holds the ids a command made.
type Created struct {
	Space    string `json:"space,omitempty"`
	Tab      string `json:"tab,omitempty"`
	Pane     string `json:"pane,omitempty"`
	Terminal string `json:"terminal,omitempty"`
}

// Error is a command the app refused.
type Error struct {
	Command string
	Message string
}

func (e *Error) Error() string { return "herdr-app " + e.Command + ": " + e.Message }

// IsUnknownCommand reports whether err is the app refusing a command it doesn't know, as an app
// older than the command does (`unknown command "tab.move": ...`). Callers skip what the command
// would do rather than fail.
func IsUnknownCommand(err error) bool {
	ae, ok := errors.AsType[*Error](err)
	return ok && strings.Contains(ae.Message, "unknown command")
}

// CLI drives the app through the herdr-app binary.
type CLI struct {
	// Bin is the herdr-app executable (default "herdr-app" on PATH).
	Bin string
	// Env is added to the process environment, e.g. HERDR_APP_HOME to pick another window.
	Env []string
}

var _ App = (*CLI)(nil)

// noWindowExit is herdr-app's exit code when no window is listening.
const noWindowExit = 2

func (c *CLI) run(ctx context.Context, command string, args ...string) ([]byte, error) {
	bin := c.Bin
	if bin == "" {
		bin = "herdr-app"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s not found", ErrUnavailable, bin)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		msg := strings.TrimSpace(stderr.String())
		if exit.ExitCode() == noWindowExit || strings.Contains(msg, "no Herdr window") {
			return nil, fmt.Errorf("%w: %s", ErrUnavailable, msg)
		}
		var body struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(stdout.Bytes(), &body) == nil && body.Error != "" {
			msg = body.Error
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, &Error{Command: command, Message: msg}
	}
	if err != nil {
		return nil, fmt.Errorf("herdr-app %s: %w", command, err)
	}
	return stdout.Bytes(), nil
}

// Version is the app's version as herdr-app --version prints it ("herdr-app 0.1.18"). A missing
// herdr-app is app.ErrUnavailable.
func (c *CLI) Version(ctx context.Context) (string, error) {
	out, err := c.run(ctx, "--version", "--version")
	return strings.TrimSpace(string(out)), err
}

// do runs one app command with its arguments as a JSON object and decodes the reply into out.
func (c *CLI) do(ctx context.Context, command string, args, out any) error {
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	stdout, err := c.run(ctx, command, "do", command, string(b))
	if err != nil {
		return err
	}
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(stdout, &body) == nil && body.Error != "" {
		return &Error{Command: command, Message: body.Error}
	}
	if out == nil || len(bytes.TrimSpace(stdout)) == 0 {
		return nil
	}
	if err := json.Unmarshal(stdout, out); err != nil {
		return fmt.Errorf("herdr-app %s: decode reply: %w", command, err)
	}
	return nil
}

// List runs `herdr-app ls`.
func (c *CLI) List(ctx context.Context) (Layout, error) {
	out, err := c.run(ctx, "ls", "ls")
	if err != nil {
		return Layout{}, err
	}
	var l Layout
	if err := json.Unmarshal(out, &l); err != nil {
		return Layout{}, fmt.Errorf("herdr-app ls: decode: %w", err)
	}
	return l, nil
}

// NewSpace runs space.new. If the reply lacks the space or tab id, they are looked up from the new
// terminal in `ls`.
func (c *CLI) NewSpace(ctx context.Context, p NewSpace) (Created, error) {
	var cr Created
	err := c.do(ctx, "space.new", p, &cr)
	if p.Focus != nil && unknownFocus(err) {
		p.Focus, cr = nil, Created{}
		err = c.do(ctx, "space.new", p, &cr)
	}
	if err != nil {
		return Created{}, err
	}
	return c.complete(ctx, "space.new", cr)
}

// NewTab runs tab.new, filling in the tab id from `ls` if the reply lacks it.
func (c *CLI) NewTab(ctx context.Context, p NewTab) (Created, error) {
	var cr Created
	err := c.do(ctx, "tab.new", p, &cr)
	if p.Focus != nil && unknownFocus(err) {
		p.Focus, cr = nil, Created{}
		err = c.do(ctx, "tab.new", p, &cr)
	}
	if err != nil {
		return Created{}, err
	}
	return c.complete(ctx, "tab.new", cr)
}

// unknownFocus reports whether err is an app older than the focus argument refusing it. Such an
// app always shows what it makes, so the command is retried without focus.
func unknownFocus(err error) bool {
	ae, ok := errors.AsType[*Error](err)
	return ok && strings.Contains(ae.Message, "unknown argument") && strings.Contains(ae.Message, "focus")
}

func (c *CLI) complete(ctx context.Context, command string, cr Created) (Created, error) {
	if cr.Space != "" && cr.Tab != "" {
		return cr, nil
	}
	if cr.Terminal == "" {
		return cr, &Error{Command: command, Message: "reply names no terminal to find the new space and tab by"}
	}
	l, err := c.List(ctx)
	if err != nil {
		return cr, err
	}
	s, t, ok := l.FindTerminal(cr.Terminal)
	if !ok {
		return cr, &Error{Command: command, Message: "new terminal " + cr.Terminal + " is not in the layout"}
	}
	cr.Space, cr.Tab = s.ID, t.ID
	return cr, nil
}

// RenameSpace runs space.rename.
func (c *CLI) RenameSpace(ctx context.Context, id, name string) error {
	return c.do(ctx, "space.rename", map[string]string{"id": id, "name": name}, nil)
}

// RenameTab runs tab.rename.
func (c *CLI) RenameTab(ctx context.Context, id, name string) error {
	return c.do(ctx, "tab.rename", map[string]string{"id": id, "name": name}, nil)
}

// CloseTab runs tab.close without asking the person.
func (c *CLI) CloseTab(ctx context.Context, id string) error {
	return c.do(ctx, "tab.close", map[string]any{"id": id, "confirmed": true}, nil)
}

// MoveTab runs tab.move.
func (c *CLI) MoveTab(ctx context.Context, id string, index int) error {
	return c.do(ctx, "tab.move", map[string]any{"id": id, "index": index}, nil)
}

// FocusAgent runs agent.focus.
func (c *CLI) FocusAgent(ctx context.Context, terminal string) error {
	return c.do(ctx, "agent.focus", map[string]string{"terminal": terminal}, nil)
}
