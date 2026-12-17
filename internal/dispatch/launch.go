package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/ticket"
)

// launch is what a ticket's and a job's worker start share, from the worktree to the first
// prompt. res.Plan says where the worker lives.
type launch struct {
	// reuse carries on in an existing worktree (a redispatch); otherwise one must not exist yet.
	reuse    bool
	settings Settings
	prompt   string
	env      map[string]string
	// beforeSend, if set, runs once the worker is up, right before the prompt goes out.
	beforeSend func(addr string) error
}

// launch cuts (or reuses) the worktree, runs the project's setup commands in a fresh one, writes
// the worker's settings, opens its terminal in a tab, records it, waits for it to boot and sends
// the prompt. It fills in res, names the step it is on
// in *step, and pushes onto u what undoes each step done.
func (d *Dispatcher) launch(ctx context.Context, l launch, res *Result, u *undo, step *string) error {
	data := d.data()
	root, plan := d.root(), res.Plan

	*step = "worktree"
	_, err := os.Stat(plan.Worktree)
	switch {
	case err == nil && l.reuse:
		// The dead worker's worktree, with whatever it left uncommitted: carry on in it.
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s already exists (reap %s first)", plan.Worktree, plan.ID)
	default:
		if err := os.MkdirAll(filepath.Dir(plan.Worktree), 0o755); err != nil {
			return err
		}
		*step = "slot"
		n, err := d.claimSlot(ctx, plan.Worktree, plan.ID.String(), "")
		if err != nil {
			return err
		}
		if n > 0 {
			// Undo runs last-first: the slot goes free after teardown and the worktree's removal.
			u.push(func(context.Context) error { return d.releaseSlot(plan.Worktree) })
			plan.Slot, res.Slot = n, n
		}
		*step = "worktree"
		base, err := d.base(ctx, plan)
		if err != nil {
			return err
		}
		created, err := d.Git.AddWorktree(ctx, root, plan.Worktree, plan.Branch, base)
		if err != nil {
			return err
		}
		if created {
			u.push(func(ctx context.Context) error { return d.Git.DeleteBranch(ctx, root, plan.Branch) })
		}
		u.push(func(ctx context.Context) error { return d.Git.RemoveWorktree(ctx, root, plan.Worktree) })

		*step = "setup"
		if len(d.Config.Setup) > 0 {
			// Undo runs last-first: teardown, even after a setup that failed partway, comes before
			// the worktree goes.
			u.push(func(ctx context.Context) error { return d.teardown(ctx, plan) })
			if err := hook.Run(ctx, plan.Worktree, HookEnv(root, plan), d.Config.Setup, d.HookTimeout); err != nil {
				return err
			}
		}
	}

	*step = "settings"
	// Messages that reach the worker while it works go to the job's inbox, which its hooks hand
	// over (internal/inbox).
	bin, err := rotorBin()
	if err != nil {
		return err
	}
	box := inbox.Dir(data, plan.ID.Job)
	l.settings.Hooks = InboxHooks(bin)
	l.settings.AutoMode.Allow = append(slices.Clip(l.settings.AutoMode.Allow), InboxRule(box))
	env := maps.Clone(l.env)
	if env == nil {
		env = map[string]string{}
	}
	env[inbox.Env] = box
	// The worktree's slot: claimed above, or the one a worktree carried on in keeps.
	env = SlotEnv(env, data, plan.Worktree)
	if res.Slot == 0 {
		res.Slot = slot.Of(data, plan.Worktree)
	}
	settings, err := writeSettings(SettingsPath(d.data(), plan.ID), l.settings)
	if err != nil {
		return err
	}

	*step = "space"
	space, err := d.space(ctx, res)
	if err != nil {
		return err
	}

	*step = "run"
	argv, session := ExpandSession(d.Config.Worker.Command)
	labels := d.labels(plan.ID)
	labels[hc.LabelRole] = hc.RoleWorker
	term, tab, err := app.OpenTerminalTab(ctx, d.App, d.Core, space, plan.Tab, hc.RunParams{
		Argv:   append(argv, "--settings", settings),
		Cwd:    plan.Worktree,
		Env:    env,
		Labels: labels,
		Name:   plan.Name,
	}, app.ShowTimeout(d.ShowTimeout), app.ShowPoll(d.Poll))
	if err != nil {
		return err
	}
	res.Terminal, res.Session = term.Address, session
	if tab.ID != "" {
		res.Space, res.TabID = space, tab.ID
	} else if res.Headless == "" {
		res.Headless = "app unavailable"
	}
	tabID := res.TabID
	u.push(func(ctx context.Context) error {
		return app.CloseTerminalTab(ctx, d.App, d.Core, term.Address, tabID)
	})

	*step = "record"
	if err := saveRecord(data, plan.ID, Record{Terminal: term.Address, Space: res.Space, Tab: res.TabID, Session: session}); err != nil {
		return err
	}
	u.push(func(context.Context) error { return removeRecord(data, plan.ID) })

	*step = "boot"
	if err := d.boot(ctx, term.Address); err != nil {
		return err
	}

	*step = "send"
	if l.beforeSend != nil {
		if err := l.beforeSend(term.Address); err != nil {
			return err
		}
	}
	sent, err := hc.SendWhenReady(ctx, d.Core, hc.SendParams{Terminal: term.Address, Text: l.prompt})
	if err != nil {
		return err
	}
	if sent.Outcome != hc.SendDelivered {
		return fmt.Errorf("worker %s is %s", term.Address, sent)
	}
	return nil
}

// FetchTimeout bounds the fetch before a new branch is cut.
const FetchTimeout = 30 * time.Second

// base is what plan's branch starts from if it doesn't exist yet: d.Base when set, else the
// remote's default branch, fetched first, so a new branch has every PR merged so far. Under
// merge_policy local without local_push, local merges never reach the remote, so it is the local
// default branch instead (still fetched and fast-forwarded first). An existing branch is checked
// out as it is, so base doesn't matter (and nothing is fetched). With no remote it is HEAD; when
// the fetch fails (offline) it is HEAD too, with a warning in the job's log.
func (d *Dispatcher) base(ctx context.Context, plan Plan) (string, error) {
	if d.Base != "" {
		return d.Base, nil
	}
	root := d.root()
	data := d.data()
	if exists, err := d.Git.BranchExists(ctx, root, plan.Branch); err != nil || exists {
		return "HEAD", err
	}
	remote, err := d.Git.Remote(ctx, root)
	if err != nil || remote == "" {
		return "HEAD", err
	}
	def, err := d.Git.DefaultBranch(ctx, root, remote)
	if err == nil {
		fctx, cancel := context.WithTimeout(ctx, FetchTimeout)
		err = d.Git.Fetch(fctx, root, remote, def)
		cancel()
		if err == nil {
			ref := "refs/remotes/" + remote + "/" + def
			if d.Config.MergePolicy == config.MergeLocal && !d.Config.LocalPush {
				ref = "refs/heads/" + def
			}
			return ref, d.fastForward(ctx, plan, remote, def)
		}
		err = fmt.Errorf("fetch %s %s failed: %w", remote, def, err)
	} else {
		err = fmt.Errorf("find %s's default branch: %w", remote, err)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "HEAD", events.Append(data, events.Event{Ticket: plan.ID.String(), Actor: string(ticket.Rotor),
		Detail: "warning: " + err.Error() + "; cut " + plan.Branch + " from HEAD"})
}

// fastForward brings the main checkout's default branch up to the remote ref base just fetched, and
// logs what it did or why it couldn't. Up to date logs nothing. A git error is a warning: the branch
// is still cut from the remote ref.
func (d *Dispatcher) fastForward(ctx context.Context, plan Plan, remote, def string) error {
	root := d.root()
	data := d.data()
	res, err := d.Git.FastForward(ctx, root, remote, def)
	detail := res.String()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		detail = "warning: fast-forward " + def + ": " + gitx.FirstLine(err.Error())
	}
	if detail == "" {
		return nil
	}
	return events.Append(data, events.Event{Ticket: plan.ID.String(), Actor: string(ticket.Rotor), Detail: detail})
}
