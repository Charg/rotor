// Package setup implements `rotor init`: it gives a repository a rotor.toml, keeps rotor's state
// out of git, and makes sure the project's herdr space and its mgmt and board terminals exist.
// Every step is idempotent: a second run changes nothing.
package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// Labels rotor puts on its terminals.
const (
	LabelProject = "rotor.project"
	LabelRole    = "rotor.role"
)

// Roles of the project terminals init keeps running, one tab each.
const (
	RoleMgmt  = "mgmt"
	RoleBoard = "board"
)

// Ignored are the .gitignore entries init adds: rotor's runtime state and the ticket tracker.
var Ignored = []string{ticket.RotorDir + "/", ticket.ScratchDir + "/"}

// Init sets up one project. Core and App are required; an App that reports app.ErrUnavailable
// makes init skip the space and tabs (headless).
type Init struct {
	// Root is the main checkout.
	Root string
	// Board is the argv of the board terminal: this rotor binary.
	Board []string
	Core  hc.API
	App   app.App
	// Out gets one line per step saying what was found or done.
	Out io.Writer
}

// Run performs every step in order and stops at the first error.
func (in *Init) Run(ctx context.Context) error {
	if len(in.Board) == 0 {
		return errors.New("init: no board command")
	}
	if err := in.writeConfig(); err != nil {
		return err
	}
	cfg, err := config.Load(in.Root)
	if err != nil {
		return err
	}
	if err := in.ignore(); err != nil {
		return err
	}
	ws, err := in.space(ctx, cfg)
	if err != nil {
		return err
	}
	for _, r := range []struct {
		role string
		argv []string
	}{{RoleMgmt, cfg.Mgmt.Command}, {RoleBoard, in.Board}} {
		if err := in.terminal(ctx, cfg, &ws, r.role, r.argv); err != nil {
			return fmt.Errorf("%s terminal: %w", r.role, err)
		}
	}
	return nil
}

func (in *Init) say(format string, args ...any) {
	if in.Out != nil {
		fmt.Fprintf(in.Out, format+"\n", args...)
	}
}

// writeConfig writes the commented default rotor.toml unless one exists.
func (in *Init) writeConfig() error {
	path := filepath.Join(in.Root, config.FileName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		in.say("%s: present", config.FileName)
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(DefaultConfig(config.Default(in.Root).Project))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	in.say("%s: written with the defaults, edit it to taste", config.FileName)
	return nil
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
	// spare is the tab space.new made along with a new space (named RoleMgmt), waiting to be used
	// by the first terminal that needs a tab, and the placeholder terminal the app started in it.
	spare, spareTerm string
	// created is the new space's first tab, for as long as the space is new.
	created string
}

// space finds the project's space from app.json, or creates it and records it there.
func (in *Init) space(ctx context.Context, cfg config.Config) (window, error) {
	layout, err := in.App.List(ctx)
	if errors.Is(err, app.ErrUnavailable) {
		in.say("herdr app: not available, skipping the space and tabs (headless)")
		return window{}, nil
	}
	if err != nil {
		return window{}, err
	}
	st, err := app.LoadState(in.Root)
	if err != nil {
		return window{}, err
	}
	if st.SpaceID != "" {
		if s, ok := layout.Space(st.SpaceID); ok {
			in.say("space %s: %s", s.Name, s.ID)
			return window{space: s.ID, layout: layout}, nil
		}
		in.say("space %s: gone from the app, making a new one", st.SpaceID)
	}
	cr, err := in.App.NewSpace(ctx, app.NewSpace{
		Name: cfg.Project, Folder: in.Root, Tab: RoleMgmt, Focus: new(false),
	})
	if err != nil {
		return window{}, err
	}
	if err := app.SaveState(in.Root, app.State{SpaceID: cr.Space}); err != nil {
		return window{}, err
	}
	in.say("space %s: created %s", cfg.Project, cr.Space)
	return window{space: cr.Space, layout: layout, spare: cr.Tab, spareTerm: cr.Terminal, created: cr.Tab}, nil
}

// inSpace reports whether t is labelled into a tab of the window's space that still exists.
func (w window) inSpace(t hc.Terminal) bool {
	if t.Label(app.LabelSpace) != w.space {
		return false
	}
	s, _, ok := w.layout.Tab(t.Label(app.LabelTab))
	return ok && s.ID == w.space
}

// tab returns a tab for role: the new space's spare tab, else a new one. placeholder is the
// terminal the app started in it, to be dropped once role's terminal is in.
func (in *Init) tab(ctx context.Context, w *window, role string) (tab, placeholder string, err error) {
	if w.spare != "" {
		tab, placeholder = w.spare, w.spareTerm
		w.spare, w.spareTerm = "", ""
		if role != RoleMgmt {
			if err := in.App.RenameTab(ctx, tab, role); err != nil {
				return "", "", err
			}
		}
		return tab, placeholder, nil
	}
	cr, err := in.App.NewTab(ctx, app.NewTab{Space: w.space, Name: role, Folder: in.Root, Focus: new(false)})
	if err != nil {
		return "", "", err
	}
	return cr.Tab, cr.Terminal, nil
}

// drop ends and forgets a terminal: the placeholder the app started with a tab, or an exited
// terminal that was replaced.
func (in *Init) drop(ctx context.Context, addr string) error {
	if addr == "" {
		return nil
	}
	if _, err := in.Core.Kill(ctx, addr); err != nil && !hc.IsKind(err, hc.KindNotFound) && !hc.IsKind(err, hc.KindFinished) {
		return fmt.Errorf("end terminal %s: %w", addr, err)
	}
	if err := in.Core.Remove(ctx, addr); err != nil && !hc.IsKind(err, hc.KindNotFound) {
		return fmt.Errorf("remove terminal %s: %w", addr, err)
	}
	return nil
}

// terminal makes sure role's terminal is running and, with the app, shown in its own tab. A
// replacement for exited ones takes one's tab if that is still open, and the exited ones are removed.
func (in *Init) terminal(ctx context.Context, cfg config.Config, w *window, role string, argv []string) error {
	labels := map[string]string{LabelProject: cfg.Project, LabelRole: role}
	ts, err := hc.ListByLabels(ctx, in.Core, labels, true)
	if err != nil {
		return err
	}
	var live, exited []hc.Terminal
	reuse := "" // the tab of an exited terminal still open in the space
	for _, t := range ts {
		switch {
		case t.Live():
			live = append(live, t)
		default:
			exited = append(exited, t)
			if w.inSpace(t) {
				reuse = t.Label(app.LabelTab)
			}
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
		tab, placeholder, err := in.tab(ctx, w, role)
		if err != nil {
			return err
		}
		if _, err := in.Core.Label(ctx, t.Address, map[string]string{app.LabelSpace: w.space, app.LabelTab: tab}); err != nil {
			return err
		}
		in.say("%s: running as %s, moved into tab %s", role, t.Address, tab)
		return in.drop(ctx, placeholder)
	}

	p := hc.RunParams{Argv: argv, Cwd: in.Root, Labels: labels, Name: cfg.Project + "-" + role}
	var tab, placeholder string
	switch {
	case w.space == "":
	case reuse != "":
		tab = reuse
	default:
		tab, placeholder, err = in.tab(ctx, w, role)
		if err != nil {
			return err
		}
	}
	if tab != "" {
		p.Labels[app.LabelSpace], p.Labels[app.LabelTab] = w.space, tab
	}
	t, err := in.Core.Run(ctx, p)
	if err != nil {
		if placeholder != "" && tab != w.created {
			// Don't leave an empty tab behind. A new space's first tab stays: it holds the space.
			_ = in.App.CloseTab(ctx, tab)
		}
		return err
	}
	if tab == "" {
		in.say("%s: started %s", role, t.Address)
	} else {
		in.say("%s: started %s in tab %s", role, t.Address, tab)
	}
	for _, x := range exited {
		if err := in.drop(ctx, x.Address); err != nil {
			return err
		}
	}
	return in.drop(ctx, placeholder)
}
