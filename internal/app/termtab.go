package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/Charg/rotor/internal/hc"
)

// Defaults for OpenTerminalTab's wait for the app to show the new terminal in its tab.
const (
	DefaultShowTimeout = 10 * time.Second
	DefaultShowPoll    = 250 * time.Millisecond
)

// RollbackTimeout bounds undoing a launch that failed or was cancelled (see Rollback). It is a
// variable so tests can shorten it.
var RollbackTimeout = 10 * time.Second

// Rollback returns the context to undo a failed launch on: ctx's values without its cancellation
// or deadline, bounded by RollbackTimeout. A launch cancelled because rotor is quitting still
// cleans up after itself, and a core that never answers can't hold the undo up for long.
func Rollback(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), RollbackTimeout)
}

// OpenOption tunes OpenTerminalTab.
type OpenOption func(*openOptions)

type openOptions struct {
	showTimeout, showPoll time.Duration
}

// ShowTimeout bounds the wait for the app to show the new terminal in its tab (default
// DefaultShowTimeout). Zero keeps the default.
func ShowTimeout(d time.Duration) OpenOption {
	return func(o *openOptions) {
		if d > 0 {
			o.showTimeout = d
		}
	}
}

// ShowPoll is how often the layout is checked during that wait (default DefaultShowPoll). Zero
// keeps the default.
func ShowPoll(d time.Duration) OpenOption {
	return func(o *openOptions) {
		if d > 0 {
			o.showPoll = d
		}
	}
}

// OpenTerminalTab starts p in the core and shows it in a new tab named tabName in space spaceID.
//
// The app makes the tab (tab.new), which comes with a shell of its own. p then runs through the
// core with the tab's herdr.space and herdr.tab labels merged into its labels, so env, name and
// no_parent stay under rotor's control. Once `ls` shows the new terminal in the tab, the shell is
// ended and removed; removing it earlier could close the tab under the new terminal. A program
// that exits before the app shows it (a command that fails at once) ran all the same: the app
// never lays out a finished terminal, so the shell is removed and the Tab is returned with no
// Terminals, for CloseTerminalTab to close like any other. If the app never shows a terminal that
// is still running (ShowTimeout), or any step fails or ctx is cancelled, everything made so far is
// undone on a Rollback context, and the error joins the failure with anything the undo hit.
//
// When spaceID is empty, a is nil or the app is unavailable, it just runs p, headless, and returns
// a zero Tab.
func OpenTerminalTab(ctx context.Context, a App, core hc.API, spaceID, tabName string, p hc.RunParams, opts ...OpenOption) (hc.Terminal, Tab, error) {
	o := openOptions{showTimeout: DefaultShowTimeout, showPoll: DefaultShowPoll}
	for _, opt := range opts {
		opt(&o)
	}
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
		rb, cancel := Rollback(ctx)
		defer cancel()
		return hc.Terminal{}, Tab{}, errors.Join(
			&Error{Command: "tab.new", Message: "reply names no tab"}, dropTerminal(rb, core, cr.Terminal))
	}

	p.Labels = maps.Clone(p.Labels)
	if p.Labels == nil {
		p.Labels = map[string]string{}
	}
	p.Labels[LabelSpace], p.Labels[LabelTab] = spaceID, cr.Tab
	t, err := core.Run(ctx, p)
	if err != nil {
		rb, cancel := Rollback(ctx)
		defer cancel()
		return hc.Terminal{}, Tab{}, errors.Join(err, closeTab(rb, a, core, cr.Tab, cr.Terminal))
	}
	undo := func(err error) (hc.Terminal, Tab, error) {
		rb, cancel := Rollback(ctx)
		defer cancel()
		return hc.Terminal{}, Tab{}, errors.Join(err,
			CloseTerminalTab(rb, a, core, t.Address, cr.Tab), dropTerminal(rb, core, cr.Terminal))
	}
	pane, exited, err := waitShown(ctx, a, core, t.Address, cr.Tab, o.showTimeout, o.showPoll)
	if err != nil {
		return undo(err)
	}
	if err := dropTerminal(ctx, core, cr.Terminal); err != nil {
		return undo(fmt.Errorf("remove the tab's own terminal: %w", err))
	}
	tab := Tab{ID: cr.Tab, Name: tabName}
	if !exited {
		tab.Terminals = []Pane{pane}
	}
	return t, tab, nil
}

// WaitShown waits until the app's layout shows terminal addr in tab tabID, as it does for a
// terminal labelled into that tab. Only ShowTimeout and ShowPoll apply.
func WaitShown(ctx context.Context, a App, addr, tabID string, opts ...OpenOption) (Pane, error) {
	o := openOptions{showTimeout: DefaultShowTimeout, showPoll: DefaultShowPoll}
	for _, opt := range opts {
		opt(&o)
	}
	pane, _, err := waitShown(ctx, a, nil, addr, tabID, o.showTimeout, o.showPoll)
	return pane, err
}

// WaitShownOrExited is WaitShown for a terminal rotor just started: it also stops, with exited
// true and no error, once addr has finished or is gone from the core, as the app never shows a
// finished terminal. Such a program counts as started (see OpenTerminalTab).
func WaitShownOrExited(ctx context.Context, a App, core hc.API, addr, tabID string, opts ...OpenOption) (Pane, bool, error) {
	o := openOptions{showTimeout: DefaultShowTimeout, showPoll: DefaultShowPoll}
	for _, opt := range opts {
		opt(&o)
	}
	return waitShown(ctx, a, core, addr, tabID, o.showTimeout, o.showPoll)
}

// waitShown waits until the app's layout shows terminal addr in tab. With a core, it also stops
// with exited true once addr has finished or is gone from the core: the app won't show it then.
func waitShown(ctx context.Context, a App, core hc.API, addr, tab string, timeout, poll time.Duration) (Pane, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		l, err := a.List(ctx)
		if err != nil && ctx.Err() == nil {
			return Pane{}, false, err
		}
		if err == nil {
			if _, tb, ok := l.FindTerminal(addr); ok && tb.ID == tab {
				for _, p := range tb.Terminals {
					if p.Terminal == addr {
						return p, false, nil
					}
				}
			}
		}
		if core != nil {
			if t, err := core.Get(ctx, addr); hc.IsKind(err, hc.KindNotFound) || (err == nil && !t.Live()) {
				return Pane{}, true, nil
			}
		}
		select {
		case <-ctx.Done():
			return Pane{}, false, fmt.Errorf("app never showed %s in tab %s: %w", addr, tab, ctx.Err())
		case <-tick.C:
		}
	}
}

// CloseTerminalTab undoes OpenTerminalTab: it ends and removes terminal, then closes tabID unless
// it is "". A terminal or tab that is already gone, a nil App, or an unavailable app is not an
// error. The tab is closed even if the terminal can't be removed.
func CloseTerminalTab(ctx context.Context, a App, core hc.API, terminal, tabID string) error {
	errs := []error{dropTerminal(ctx, core, terminal)}
	if tabID != "" && a != nil {
		errs = append(errs, closeIfOpen(ctx, a, tabID))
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
func closeTab(ctx context.Context, a App, core hc.API, tabID, shell string) error {
	var errs []error
	if err := a.CloseTab(ctx, tabID); err != nil && !errors.Is(err, ErrUnavailable) {
		errs = append(errs, fmt.Errorf("close tab %s: %w", tabID, err))
	}
	return errors.Join(append(errs, dropTerminal(ctx, core, shell))...)
}

// dropTerminal ends and forgets a terminal. One that is already finished or gone is fine. The
// program may take a moment to exit after the kill, so removal is retried while it is still live.
func dropTerminal(ctx context.Context, core hc.API, addr string) error {
	if addr == "" {
		return nil
	}
	if _, err := core.Kill(ctx, addr); hc.IsKind(err, hc.KindNotFound) {
		return nil
	} else if err != nil && !hc.IsKind(err, hc.KindFinished) {
		return fmt.Errorf("end terminal %s: %w", addr, err)
	}
	for range 50 {
		err := core.Remove(ctx, addr)
		switch {
		case err == nil, hc.IsKind(err, hc.KindNotFound):
			return nil
		case !hc.IsKind(err, hc.KindLive):
			return fmt.Errorf("remove terminal %s: %w", addr, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("terminal %s is still live after being killed", addr)
}
