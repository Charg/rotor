package doctor_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/slot"
)

func TestCheckSlotsOff(t *testing.T) {
	r := doctor.CheckSlots(config.Config{Data: t.TempDir()})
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
	r := doctor.CheckSlots(cfg)
	if want := "1..8, busy probe: 1 in use: 3 " + wt + " (00004)"; r.Level != doctor.Pass || r.Detail != want {
		t.Errorf("result = %+v, want detail %q", r, want)
	}
	if r := doctor.CheckSlots(config.Config{Data: t.TempDir(), Slots: cfg.Slots}); r.Detail != "1..8, busy probe: none in use" {
		t.Errorf("none in use: %+v", r)
	}
}

func TestCheckSlotsOrphaned(t *testing.T) {
	data := t.TempDir()
	wt := t.TempDir()
	for _, rec := range []slot.Record{{Slot: 1, Worktree: wt, Job: "00004"}, {Slot: 2, Worktree: "/nowhere/00005", Job: "00005"}} {
		if err := slot.Claim(data, rec); err != nil {
			t.Fatal(err)
		}
	}
	r := doctor.CheckSlots(config.Config{Data: data, Slots: config.Slots{Min: 1, Max: 2}})
	if r.Level != doctor.Warn || r.Fix != doctor.SlotsFix ||
		!strings.Contains(r.Detail, "1 in use: 1 "+wt) || !strings.Contains(r.Detail, "1 orphaned (worktree gone): 2 /nowhere/00005 (00005)") {
		t.Errorf("result = %+v", r)
	}
}
