package app

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/Charg/rotor/internal/hc"
)

// OpenTerminalTab starts p in the core and shows it in a new tab named tabName in space spaceID.
//
// The app makes the tab (tab.new) with a shell in it; p then runs through the core with the tab's
// herdr.space and herdr.tab labels added (so env, name and no_parent stay under rotor's control),
// and the shell is ended and removed. On any failure everything it made is undone.
//
// When spaceID is empty or the app is unavailable it just runs p, headless, and returns a zero
// Tab.
func OpenTerminalTab(ctx context.Context, a App, core hc.API, spaceID, tabName string, p hc.RunParams) (hc.Terminal, Tab, error) {
	if spaceID == "" || a == nil {
		t, err := core.Run(ctx, p)
		return t, Tab{}, err
	}
	cr, err := a.NewTab(ctx, NewTab{Space: spaceID, Name: tabName, Folder: p.Cwd, Focus: new(false)})
	if errors.Is(err, ErrUnavailable) {
		t, err := core.Run(ctx, p)
		return t, Tab{}, err
	}
	if err != nil {
		return hc.Terminal{}, Tab{}, err
	}
	if cr.Tab == "" {
		_ = closeTab(ctx, a, cr.Tab, cr.Terminal, core)
		return hc.Terminal{}, Tab{}, &Error{Command: "tab.new", Message: "reply names no tab"}
	}

	p.Labels = maps.Clone(p.Labels)
	if p.Labels == nil {
		p.Labels = map[string]string{}
	}
	p.Labels[LabelSpace], p.Labels[LabelTab] = spaceID, cr.Tab
	t, err := core.Run(ctx, p)
	if err != nil {
		if cerr := closeTab(ctx, a, cr.Tab, cr.Terminal, core); cerr != nil {
			return hc.Terminal{}, Tab{}, errors.Join(err, cerr)
		}
		return hc.Terminal{}, Tab{}, err
	}
	if err := dropTerminal(ctx, core, cr.Terminal); err != nil {
		err = fmt.Errorf("remove the tab's shell: %w", err)
		if cerr := CloseTerminalTab(ctx, a, core, t.Address, Tab{ID: cr.Tab}); cerr != nil {
			err = errors.Join(err, cerr)
		}
		return hc.Terminal{}, Tab{}, err
	}
	return t, Tab{ID: cr.Tab, Name: tabName, Terminals: []Pane{{Terminal: t.Address, Pane: cr.Pane}}}, nil
}

// CloseTerminalTab undoes OpenTerminalTab: it ends and removes terminal, then closes tab unless it
// is the zero Tab. A terminal or tab that is already gone, or an unavailable app, is not an error.
// The tab is closed even if the terminal can't be removed.
func CloseTerminalTab(ctx context.Context, a App, core hc.API, terminal string, tab Tab) error {
	errs := []error{dropTerminal(ctx, core, terminal)}
	if tab.ID != "" && a != nil {
		errs = append(errs, closeIfOpen(ctx, a, tab.ID))
	}
	return errors.Join(errs...)
}

func closeIfOpen(ctx context.Context, a App, tabID string) error {
	l, err := a.List(ctx)
	if errors.Is(err, ErrUnavailable) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, _, ok := l.Tab(tabID); !ok {
		return nil
	}
	if err := a.CloseTab(ctx, tabID); err != nil && !errors.Is(err, ErrUnavailable) {
		return fmt.Errorf("close tab %s: %w", tabID, err)
	}
	return nil
}

// closeTab closes a tab rotor just made, and its shell in case closing the tab doesn't end it.
func closeTab(ctx context.Context, a App, tabID, shell string, core hc.API) error {
	var errs []error
	if tabID != "" {
		if err := a.CloseTab(ctx, tabID); err != nil && !errors.Is(err, ErrUnavailable) {
			errs = append(errs, fmt.Errorf("close tab %s: %w", tabID, err))
		}
	}
	if err := dropTerminal(ctx, core, shell); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// dropTerminal ends and forgets a terminal. One that is already finished or gone is fine.
func dropTerminal(ctx context.Context, core hc.API, addr string) error {
	if addr == "" {
		return nil
	}
	if _, err := core.Kill(ctx, addr); err != nil && !hc.IsKind(err, hc.KindNotFound) && !hc.IsKind(err, hc.KindFinished) {
		return fmt.Errorf("end terminal %s: %w", addr, err)
	}
	if err := core.Remove(ctx, addr); err != nil && !hc.IsKind(err, hc.KindNotFound) {
		return fmt.Errorf("remove terminal %s: %w", addr, err)
	}
	return nil
}
