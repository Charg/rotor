package doctor

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/slot"
)

// SlotsFix is how to free slot records whose worktree is gone.
const SlotsFix = "free them with `rotor reap --stale --yes`"

// SlotsReviewFix is how to give code review a slot beside a job's own.
const SlotsReviewFix = "widen [slots] to at least two slots: a reviewed job dispatches only while one stays free for its review worktrees"

// CheckSlots is the slots check for cfg's project: the [slots] range, each slot in use with its
// worktree and job, and a warning for the orphaned ones (orphaned: the slots whose record
// reconcile.Stale calls stale, which rotor reap --stale frees) and for a range of one slot while
// code review is on, which no reviewed job can dispatch into. Without [slots] and with no records
// it says slots are off.
func CheckSlots(cfg config.Config, orphaned []int) Result {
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
	var used, gone []string
	for _, rec := range recs {
		desc := fmt.Sprintf("%d %s", rec.Slot, rec.Worktree)
		if rec.Job != "" {
			desc += " (" + rec.Job + ")"
		}
		if slices.Contains(orphaned, rec.Slot) {
			gone = append(gone, desc)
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
	var fixes []string
	if len(gone) > 0 {
		r.Detail += fmt.Sprintf("; %d orphaned (worktree gone): %s", len(gone), strings.Join(gone, ", "))
		fixes = append(fixes, SlotsFix)
	}
	if cfg.Slots.Enabled() && cfg.Slots.Count() < 2 && cfg.Review.Enabled {
		r.Detail += "; one slot leaves none for code review: reviewed jobs never dispatch"
		fixes = append(fixes, SlotsReviewFix)
	}
	if len(fixes) > 0 {
		r.Level, r.Fix = Warn, strings.Join(fixes, "; ")
	}
	return r
}
