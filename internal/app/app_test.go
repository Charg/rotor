package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
)

// fakeBin is a stand-in herdr-app: it logs its arguments and answers like the real CLI.
const fakeBin = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
if [ -n "$FAKE_NOWINDOW" ]; then
  echo "herdr-app: no Herdr window at $FAKE_DIR/herdr-app.sock: No such file or directory (os error 2)" >&2
  exit 2
fi
if [ -n "$FAKE_NOFOCUS" ]; then
  case "$3" in *'"focus"'*)
    echo "{ \"error\": \"$2: unknown argument(s): focus; valid arguments: name, folder\" }"; exit 1 ;;
  esac
fi
case "$1 $2" in
  "ls ") cat "$FAKE_DIR/layout.json" ;;
  "--version ") echo "herdr-app 0.1.18" ;;
  "do space.new") echo '{ "pane": "p9", "terminal": "t9" }' ;;
  "do tab.new") echo '{ "space": "sp1", "tab": "tb2", "pane": "p3", "terminal": "t3" }' ;;
  "do agent.focus")
    case "$3" in *t404*) echo '{ "error": "no terminal t404" }'; exit 1 ;; esac ;;
  "do tab.move")
    if [ -n "$FAKE_NOMOVE" ]; then echo '{ "error": "unknown command \"tab.move\": valid commands: tab.new" }'; exit 1; fi ;;
  "do space.rename"|"do tab.rename"|"do tab.close") ;;
  *) echo "unknown $*" >&2; exit 1 ;;
esac
`

const layout = `{"spaces":[{"id":"sp1","name":"home","folder":"/src/home","machine":null,"active":true,"tabs":[
 {"id":"tb1","name":"mgmt","active":true,"settled":false,"terminals":[{"terminal":"t1","pane":"p1","name":null,"app":"claude-code","status":"idle","sub_agents":[]}]},
 {"id":"tb9","name":null,"active":false,"settled":false,"terminals":[{"terminal":"t9","pane":"p9","name":null,"app":null,"status":null,"sub_agents":[]}]}
]}],"recent":[{"folder":"/src/old","name":"old"}]}`

func setup(t *testing.T) (*app.CLI, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "herdr-app")
	if err := os.WriteFile(bin, []byte(fakeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "layout.json"), []byte(layout), 0o600); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "log")
	return &app.CLI{Bin: bin, Env: []string{"FAKE_LOG=" + log, "FAKE_DIR=" + dir}}, log
}

func logged(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestCLI(t *testing.T) {
	c, log := setup(t)
	ctx := t.Context()

	l, err := c.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s, tab, ok := l.FindTerminal("t1")
	if !ok || s.ID != "sp1" || s.Machine != "" || tab.Name != "mgmt" || tab.Terminals[0].Status != "idle" {
		t.Fatalf("layout = %+v", l)
	}

	// space.new's reply lacks the ids: they come from ls.
	cr, err := c.NewSpace(ctx, app.NewSpace{Name: "home", Folder: "/src/home", Tab: "mgmt", Argv: []string{"claude"}, Focus: new(false)})
	if err != nil || cr.Space != "sp1" || cr.Tab != "tb9" || cr.Terminal != "t9" {
		t.Fatalf("NewSpace = %+v, %v", cr, err)
	}
	cr, err = c.NewTab(ctx, app.NewTab{Space: "sp1", Name: "t-04", Folder: "/wt/04", Argv: []string{"sh"}, Focus: new(false)})
	if err != nil || cr.Tab != "tb2" || cr.Terminal != "t3" {
		t.Fatalf("NewTab = %+v, %v", cr, err)
	}
	for _, call := range []func() error{
		func() error { return c.RenameSpace(ctx, "sp1", "home") },
		func() error { return c.RenameTab(ctx, "tb2", "t-04") },
		func() error { return c.CloseTab(ctx, "tb2") },
		func() error { return c.FocusAgent(ctx, "t3") },
		func() error { return c.MoveTab(ctx, "tb2", 1) },
	} {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		"ls",
		`do space.new {"name":"home","folder":"/src/home","tab":"mgmt","argv":["claude"],"focus":false}`,
		"ls",
		`do tab.new {"space":"sp1","name":"t-04","folder":"/wt/04","argv":["sh"],"focus":false}`,
		`do space.rename {"id":"sp1","name":"home"}`,
		`do tab.rename {"id":"tb2","name":"t-04"}`,
		`do tab.close {"confirmed":true,"id":"tb2"}`,
		`do agent.focus {"terminal":"t3"}`,
		`do tab.move {"id":"tb2","index":1}`,
	}
	if got := logged(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("invocations:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An app older than the focus argument refuses it; rotor retries without it.
func TestCLIOldAppWithoutFocus(t *testing.T) {
	c, log := setup(t)
	c.Env = append(c.Env, "FAKE_NOFOCUS=1")
	ctx := t.Context()

	cr, err := c.NewSpace(ctx, app.NewSpace{Name: "home", Folder: "/src/home", Focus: new(false)})
	if err != nil || cr.Space != "sp1" || cr.Terminal != "t9" {
		t.Fatalf("NewSpace = %+v, %v", cr, err)
	}
	cr, err = c.NewTab(ctx, app.NewTab{Space: "sp1", Name: "t-04", Focus: new(false)})
	if err != nil || cr.Tab != "tb2" {
		t.Fatalf("NewTab = %+v, %v", cr, err)
	}
	want := []string{
		`do space.new {"name":"home","folder":"/src/home","focus":false}`,
		`do space.new {"name":"home","folder":"/src/home"}`,
		"ls",
		`do tab.new {"space":"sp1","name":"t-04","focus":false}`,
		`do tab.new {"space":"sp1","name":"t-04"}`,
	}
	if got := logged(t, log); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("invocations:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCLIErrors(t *testing.T) {
	c, _ := setup(t)
	ctx := t.Context()

	err := c.FocusAgent(ctx, "t404")
	var ae *app.Error
	if !errors.As(err, &ae) || ae.Message != "no terminal t404" || errors.Is(err, app.ErrUnavailable) {
		t.Fatalf("refused command err = %v", err)
	}

	c.Env = append(c.Env, "FAKE_NOWINDOW=1")
	if _, err := c.List(ctx); !errors.Is(err, app.ErrUnavailable) || !strings.Contains(err.Error(), "no Herdr window") {
		t.Fatalf("no window err = %v", err)
	}

	missing := &app.CLI{Bin: filepath.Join(t.TempDir(), "nope")}
	if err := missing.FocusAgent(ctx, "t1"); !errors.Is(err, app.ErrUnavailable) {
		t.Fatalf("missing binary err = %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := (&app.CLI{}).List(ctx); !errors.Is(err, app.ErrUnavailable) {
		t.Fatalf("not on PATH err = %v", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	c.Env = nil
	if _, err := c.List(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled err = %v", err)
	}
}

// An app older than tab.move refuses it as an unknown command, which callers can tell apart.
func TestCLIOldAppWithoutTabMove(t *testing.T) {
	c, _ := setup(t)
	c.Env = append(c.Env, "FAKE_NOMOVE=1")
	err := c.MoveTab(t.Context(), "tb2", 1)
	if !app.IsUnknownCommand(err) {
		t.Fatalf("MoveTab on an old app err = %v, want an unknown command", err)
	}
}

func TestIsUnknownCommand(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&app.Error{Command: "tab.move", Message: `unknown command "tab.move": valid commands: tab.new`}, true},
		{fmt.Errorf("init: %w", &app.Error{Command: "tab.move", Message: `unknown command "tab.move"`}), true},
		{&app.Error{Command: "tab.move", Message: "no tab tb9"}, false},
		{&app.Error{Command: "tab.new", Message: "tab.new: unknown argument(s): focus"}, false},
		{fmt.Errorf("%w: no Herdr window", app.ErrUnavailable), false},
		{errors.New(`unknown command "tab.move"`), false},
		{nil, false},
	} {
		if got := app.IsUnknownCommand(tc.err); got != tc.want {
			t.Errorf("IsUnknownCommand(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestFakeMoveTab(t *testing.T) {
	f := apptest.New()
	ctx := t.Context()
	cr, err := f.NewSpace(ctx, app.NewSpace{Name: "home", Tab: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := f.NewTab(ctx, app.NewTab{Space: cr.Space, Name: "b"})
	c, _ := f.NewTab(ctx, app.NewTab{Space: cr.Space, Name: "c"})
	names := func() string {
		l, err := f.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := l.Space(cr.Space)
		var out []string
		for _, tb := range s.Tabs {
			out = append(out, tb.Name)
		}
		return strings.Join(out, ",")
	}

	if err := f.MoveTab(ctx, c.Tab, 1); err != nil {
		t.Fatal(err)
	}
	if got := names(); got != "c,a,b" {
		t.Fatalf("after moving c first: %s", got)
	}
	if err := f.MoveTab(ctx, c.Tab, 3); err != nil {
		t.Fatal(err)
	}
	if got := names(); got != "a,b,c" {
		t.Fatalf("after moving c last: %s", got)
	}
	if err := f.MoveTab(ctx, b.Tab, 2); err != nil {
		t.Fatal(err)
	}
	if got := names(); got != "a,b,c" {
		t.Fatalf("moving b to its own place: %s", got)
	}

	var ae *app.Error
	if err := f.MoveTab(ctx, "tb404", 1); !errors.As(err, &ae) {
		t.Fatalf("unknown tab err = %v", err)
	}
	for _, i := range []int{0, 4, -1} {
		if err := f.MoveTab(ctx, b.Tab, i); !errors.As(err, &ae) {
			t.Fatalf("index %d err = %v", i, err)
		}
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if err := f.MoveTab(done, b.Tab, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("done context err = %v", err)
	}

	f.SetNoTabMove(true)
	if err := f.MoveTab(ctx, c.Tab, 1); !app.IsUnknownCommand(err) {
		t.Fatalf("old app err = %v", err)
	}
	if got := names(); got != "a,b,c" {
		t.Fatalf("an old app moved the tab: %s", got)
	}
	f.SetNoTabMove(false)
	if err := f.MoveTab(ctx, c.Tab, 1); err != nil {
		t.Fatal(err)
	}
}

func TestFake(t *testing.T) {
	f := apptest.New()
	ctx := t.Context()
	cr, err := f.NewSpace(ctx, app.NewSpace{Name: "home", Tab: "mgmt"})
	if err != nil || cr.Space == "" || cr.Tab == "" || cr.Terminal == "" {
		t.Fatalf("NewSpace = %+v, %v", cr, err)
	}
	tab, err := f.NewTab(ctx, app.NewTab{Space: cr.Space, Name: "t-01"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.AddTerminal(tab.Tab, "t42"); err != nil {
		t.Fatal(err)
	}
	l, _ := f.List(ctx)
	if s, tb, ok := l.FindTerminal("t42"); !ok || s.ID != cr.Space || tb.ID != tab.Tab || len(tb.Terminals) != 2 {
		t.Fatalf("layout = %+v", l)
	}
	if err := f.RenameTab(ctx, tab.Tab, "t-01 fix"); err != nil {
		t.Fatal(err)
	}
	if _, tb, _ := f.Layout().Tab(tab.Tab); tb.Name != "t-01 fix" {
		t.Fatalf("rename lost: %+v", tb)
	}
	_ = f.FocusAgent(ctx, "t42")
	if got := f.Focused(); len(got) != 1 || got[0] != "t42" {
		t.Fatalf("focused = %v", got)
	}

	if err := f.CloseTab(ctx, tab.Tab); err != nil {
		t.Fatal(err)
	}
	if err := f.CloseTab(ctx, cr.Tab); err != nil {
		t.Fatal(err)
	}
	if l := f.Layout(); len(l.Spaces) != 0 {
		t.Fatalf("closing the last tab should close the space: %+v", l)
	}

	f.SetUnavailable(true)
	if err := f.FocusAgent(ctx, "t42"); !errors.Is(err, app.ErrUnavailable) {
		t.Fatalf("unavailable err = %v", err)
	}
	if got := f.Focused(); len(got) != 1 {
		t.Fatalf("focus while unavailable was recorded: %v", got)
	}
}

// Version reads herdr-app --version; a missing herdr-app is unavailable.
func TestCLIVersion(t *testing.T) {
	c, log := setup(t)
	v, err := c.Version(t.Context())
	if err != nil || v != "herdr-app 0.1.18" {
		t.Fatalf("Version = %q, %v", v, err)
	}
	if got := logged(t, log); len(got) != 1 || got[0] != "--version" {
		t.Errorf("ran %q", got)
	}
	missing := &app.CLI{Bin: filepath.Join(t.TempDir(), "nope")}
	if _, err := missing.Version(t.Context()); !errors.Is(err, app.ErrUnavailable) {
		t.Errorf("missing binary err = %v", err)
	}
}
