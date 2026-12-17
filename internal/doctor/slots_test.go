package doctor_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/slot"
)

func TestCheckSlotsOff(t *testing.T) {
	r := doctor.CheckSlots(config.Config{Data: t.TempDir()}, nil)
	if r.Name != "slots" || r.Level != doctor.Pass || r.Detail != "off (no [slots])" {
		t.Errorf("result = %+v", r)
	}
}

func TestCheckSlotsInUse(t *testing.T) {
	data := t.TempDir()
	wt := t.TempDir()
	if err := slot.Claim(data, slot.Record{Slot: 3, Worktree: wt, Job: "00004"}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Data: data, Slots: config.Slots{Min: 1, Max: 8, Busy: "true"}}
	r := doctor.CheckSlots(cfg, nil)
	if want := "1..8, busy probe: 1 in use: 3 " + wt + " (00004)"; r.Level != doctor.Pass || r.Detail != want {
		t.Errorf("result = %+v, want detail %q", r, want)
	}
	if r := doctor.CheckSlots(config.Config{Data: t.TempDir(), Slots: cfg.Slots}, nil); r.Detail != "1..8, busy probe: none in use" {
		t.Errorf("none in use: %+v", r)
	}
}

// The orphaned slots are the ones the stale finder names, reported here and not by CheckStale.
func TestCheckSlotsOrphaned(t *testing.T) {
	data := t.TempDir()
	wt := t.TempDir()
	for _, rec := range []slot.Record{{Slot: 1, Worktree: wt, Job: "00004"}, {Slot: 2, Worktree: "/nowhere/00005", Job: "00005"}} {
		if err := slot.Claim(data, rec); err != nil {
			t.Fatal(err)
		}
	}
	r := doctor.CheckSlots(config.Config{Data: data, Slots: config.Slots{Min: 1, Max: 2}}, []int{2})
	if r.Level != doctor.Warn || r.Fix != doctor.SlotsFix ||
		!strings.Contains(r.Detail, "1 in use: 1 "+wt) || !strings.Contains(r.Detail, "1 orphaned (worktree gone): 2 /nowhere/00005 (00005)") {
		t.Errorf("result = %+v", r)
	}
}

// One slot with code review on leaves review none: a warning.
func TestCheckSlotsOneSlotWithReview(t *testing.T) {
	cfg := config.Config{Data: t.TempDir(), Slots: config.Slots{Min: 1, Max: 1}, Review: config.Review{Enabled: true}}
	r := doctor.CheckSlots(cfg, nil)
	if r.Level != doctor.Warn || r.Fix != doctor.SlotsReviewFix || !strings.Contains(r.Detail, "none for code review") {
		t.Errorf("result = %+v", r)
	}
	cfg.Review.Enabled = false
	if r := doctor.CheckSlots(cfg, nil); r.Level != doctor.Pass {
		t.Errorf("review off: %+v", r)
	}
}
