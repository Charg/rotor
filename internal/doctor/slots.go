package doctor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/slot"
)

// SlotsFix is how to free slot records whose worktree is gone.
const SlotsFix = "free them with `rotor reap --stale --yes`"

// CheckSlots is the slots check for cfg's project: the [slots] range, each slot in use with its
// worktree and job, and a warning for each record whose worktree is gone (orphaned: rotor reap
// --stale frees them). Without [slots] and with no records it says slots are off.
func CheckSlots(cfg config.Config) Result {
	r := Result{Name: "slots"}
	recs, err := slot.List(cfg.Data)
	if err != nil {
		r.Level, r.Detail = Warn, "can't read the slot records: "+err.Error()
		return r
	}
	head := "off (no [slots])"
	if cfg.Slots.Enabled() {
		head = cfg.Slots.String()
		if cfg.Slots.Busy != "" {
			head += ", busy probe"
		}
	}
	var used, orphaned []string
	for _, rec := range recs {
		desc := fmt.Sprintf("%d %s", rec.Slot, rec.Worktree)
		if rec.Job != "" {
			desc += " (" + rec.Job + ")"
		}
		if _, err := os.Stat(rec.Worktree); rec.Worktree == "" || errors.Is(err, fs.ErrNotExist) {
			orphaned = append(orphaned, desc)
			continue
		}
		used = append(used, desc)
	}
	switch {
	case len(used) == 0 && cfg.Slots.Enabled():
		r.Detail = head + ": none in use"
	case len(used) == 0:
		r.Detail = head
	default:
		r.Detail = fmt.Sprintf("%s: %d in use: %s", head, len(used), strings.Join(used, ", "))
	}
	if len(orphaned) > 0 {
		r.Level, r.Fix = Warn, SlotsFix
		r.Detail += fmt.Sprintf("; %d orphaned (worktree gone): %s", len(orphaned), strings.Join(orphaned, ", "))
	}
	return r
}
