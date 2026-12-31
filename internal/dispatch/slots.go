package dispatch

import (
	"cmp"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/slot"
)

// EnvSlot names a worktree's slot (internal/slot) in its hooks' and agents' environment.
const EnvSlot = slot.Env

// SlotBusyTimeout bounds the [slots] busy probe for one slot; a probe that runs out counts as busy.
const SlotBusyTimeout = 10 * time.Second

// SlotBusy is cfg's [slots] busy probe (slot.BusyFunc): its command through hook.Run in the main
// checkout with ROTOR_SLOT set, busy when it exits 0, free when it exits non-zero, and an error
// (counted busy) when it can't run or times out. Nil when cfg has no busy command.
func SlotBusy(cfg config.Config) slot.BusyFunc {
	if cfg.Slots.Busy == "" {
		return nil
	}
	return func(ctx context.Context, n int) (bool, error) {
		err := hook.Run(ctx, cfg.Root, map[string]string{EnvSlot: strconv.Itoa(n)}, []string{cfg.Slots.Busy}, SlotBusyTimeout)
		if err == nil {
			return true, nil
		}
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			return false, nil
		}
		return false, err
	}
}

// SlotEnv adds ROTOR_SLOT to env when worktree holds a slot in data's records, and returns env.
func SlotEnv(env map[string]string, data, worktree string) map[string]string {
	if n := slot.Of(data, worktree); n > 0 {
		if env == nil {
			env = map[string]string{}
		}
		env[EnvSlot] = strconv.Itoa(n)
	}
	return env
}

// claimSlot claims the lowest free slot of the project's [slots] for worktree, of job serial or
// goal goalSlug (the other ""), and returns it; 0 when the project has no slots. A worktree that
// already holds one keeps it.
func (d *Dispatcher) claimSlot(ctx context.Context, worktree, serial, goalSlug string) (int, error) {
	s := d.Config.Slots
	if !s.Enabled() {
		return 0, nil
	}
	// A worktree re-added where one was (a resume after its directory went) keeps its slot.
	if n := slot.Of(d.data(), worktree); n > 0 {
		return n, nil
	}
	r, err := slot.Take(ctx, d.data(), s.Min, s.Max, SlotBusy(d.Config),
		slot.Record{Repo: cmp.Or(d.Config.Repo, d.Config.ProjectOf().Primary().Name), Worktree: worktree, Job: serial, Goal: goalSlug})
	return r.Slot, err
}

// releaseSlot frees the slot worktree holds, if any, whether or not the project still has slots.
func (d *Dispatcher) releaseSlot(worktree string) error {
	recs, err := slot.List(d.data())
	if err != nil {
		return err
	}
	if r, ok := slot.Find(recs, worktree); ok {
		return slot.Release(d.data(), r.Slot)
	}
	return nil
}
