package dispatch_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/testutil"
)

// lastRun is the last worker terminal.run call.
func (e *env) lastRun(t *testing.T) hc.RunParams {
	t.Helper()
	var last hc.RunParams
	for _, c := range e.core.CallsTo("terminal.run") {
		if p := c.(hc.RunParams); p.Name != "" {
			last = p
		}
	}
	if last.Name == "" {
		t.Fatal("worker never run")
	}
	return last
}

func slotRecords(t *testing.T, data string) []slot.Record {
	t.Helper()
	recs, err := slot.List(data)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// A fresh worktree claims the lowest slot neither claimed nor busy; setup and the worker see it.
func TestDispatchClaimsSlot(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Slots = config.Slots{Min: 1, Max: 4, Busy: `test "$ROTOR_SLOT" -eq 1`}
	other := slot.Record{Slot: 2, Repo: "x", Worktree: "/elsewhere", Job: "00009"}
	if err := slot.Claim(e.d.Config.Data, other); err != nil {
		t.Fatal(err)
	}
	e.d.Config.Setup = []string{`echo "$ROTOR_SLOT" > slot.txt`}
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Slot != 3 {
		t.Errorf("Result.Slot = %d, want 3", res.Slot)
	}
	if b, _ := os.ReadFile(filepath.Join(res.Worktree, "slot.txt")); string(b) != "3\n" {
		t.Errorf("setup saw ROTOR_SLOT %q, want 3", b)
	}
	if got := e.runCall(t).Env[dispatch.EnvSlot]; got != "3" {
		t.Errorf("worker ROTOR_SLOT = %q, want 3", got)
	}
	want := []slot.Record{other, {Slot: 3, Repo: e.d.Config.ProjectOf().Primary().Name, Worktree: res.Worktree, Job: "00001"}}
	if got := slotRecords(t, e.d.Config.Data); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("records = %+v, want %+v", got, want)
	}
}

// A failed setup runs teardown, with the slot still claimed, and then frees it.
func TestDispatchSetupFailsReleasesSlot(t *testing.T) {
	e := newEnv(t)
	data := e.d.Config.Data
	e.d.Config.Slots = config.Slots{Min: 5, Max: 6}
	marker := filepath.Join(t.TempDir(), "torn")
	e.d.Config.Setup = []string{"false"}
	e.d.Config.Teardown = []string{`test -e "` + slot.Path(data, 5) + `" && echo "$ROTOR_SLOT" > ` + marker}
	_, err := e.d.DispatchJob(t.Context(), 1)
	var se *dispatch.StepError
	if !errors.As(err, &se) || se.Step != "setup" || se.Undo != nil {
		t.Fatalf("err = %#v, want a StepError at setup with a clean undo", err)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "5\n" {
		t.Errorf("teardown marker = %q, %v; want teardown with slot 5 before it was freed", b, err)
	}
	if recs := slotRecords(t, data); len(recs) != 0 {
		t.Errorf("records left behind: %+v", recs)
	}
	e.assertClean(t)
}

// With every slot taken, dispatch fails at step slot and leaves nothing behind.
func TestDispatchNoFreeSlot(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Slots = config.Slots{Min: 1, Max: 1}
	if err := slot.Claim(e.d.Config.Data, slot.Record{Slot: 1, Worktree: "/elsewhere"}); err != nil {
		t.Fatal(err)
	}
	_, err := e.d.DispatchJob(t.Context(), 1)
	var se *dispatch.StepError
	if !errors.As(err, &se) || se.Step != "slot" || !errors.Is(err, slot.ErrNone) {
		t.Fatalf("err = %#v, want a StepError at slot with ErrNone", err)
	}
	e.assertClean(t)
}

// Reap runs teardown with the worktree's slot, then frees it.
func TestReapReleasesSlot(t *testing.T) {
	e := newEnv(t)
	data := e.d.Config.Data
	e.d.Config.Slots = config.Slots{Min: 1, Max: 2}
	marker := filepath.Join(t.TempDir(), "torn")
	e.d.Config.Teardown = []string{`test -e "` + slot.Path(data, 1) + `" && echo "$ROTOR_SLOT" > ` + marker}
	reapable(t, e)
	if recs := slotRecords(t, data); len(recs) != 1 {
		t.Fatalf("records after dispatch = %+v", recs)
	}
	if _, err := e.d.Reap(t.Context(), 1, false); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "1\n" {
		t.Errorf("teardown marker = %q, %v; want teardown with slot 1 before it was freed", b, err)
	}
	if recs := slotRecords(t, data); len(recs) != 0 {
		t.Errorf("records left behind: %+v", recs)
	}
	e.assertClean(t)
}

// An orphan worktree's teardown sees its slot, which is freed once the worktree is gone.
func TestRemoveOrphanReleasesSlot(t *testing.T) {
	e := newEnv(t)
	data := e.d.Config.Data
	e.d.Git = gitx.Git{}
	e.d.Config.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	marker := filepath.Join(t.TempDir(), "torn")
	e.d.Config.Teardown = []string{`test -e "` + slot.Path(data, 4) + `" && echo "$ROTOR_SLOT" > ` + marker}
	path := filepath.Join(e.d.Config.WorktreeDir(), "00009")
	testutil.Git(t, e.root, "worktree", "add", "-q", "-b", "rotor/00009-gone", path)
	if err := slot.Claim(data, slot.Record{Slot: 4, Worktree: path, Job: "00009"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.RemoveOrphanWorktree(t.Context(), "", path, 9); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "4\n" {
		t.Errorf("teardown marker = %q, %v", b, err)
	}
	if recs := slotRecords(t, data); len(recs) != 0 {
		t.Errorf("records left behind: %+v", recs)
	}
}

// A resumed job keeps its worktree's slot, also when the worktree is re-added.
func TestResumeKeepsSlot(t *testing.T) {
	for _, gone := range []bool{false, true} {
		t.Run(map[bool]string{false: "kept", true: "re-added"}[gone], func(t *testing.T) { resumeKeepsSlot(t, gone) })
	}
}

func resumeKeepsSlot(t *testing.T, gone bool) {
	e := newEnv(t)
	data := e.d.Config.Data
	e.d.Config.Slots = config.Slots{Min: 1, Max: 3}
	first, _ := failAndRetry(t, e, nil, "worker died", "")
	if first.Slot != 1 {
		t.Fatalf("first slot = %d", first.Slot)
	}
	if gone {
		testutil.Git(t, e.root, "worktree", "remove", "--force", first.Worktree)
	}
	res, err := e.d.ResumeJob(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Slot != 1 || e.lastRun(t).Env[dispatch.EnvSlot] != "1" {
		t.Errorf("resumed with slot %d, env %q; want 1", res.Slot, e.lastRun(t).Env[dispatch.EnvSlot])
	}
	if recs := slotRecords(t, data); len(recs) != 1 || recs[0].Slot != 1 {
		t.Errorf("records = %+v, want slot 1 alone", recs)
	}
}

// Without [slots] nothing changes: no ROTOR_SLOT, no records.
func TestDispatchWithoutSlots(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Setup = []string{`env > env.txt`}
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.runCall(t).Env[dispatch.EnvSlot]; ok || res.Slot != 0 {
		t.Errorf("worker got ROTOR_SLOT, slot %d", res.Slot)
	}
	if b, _ := os.ReadFile(filepath.Join(res.Worktree, "env.txt")); strings.Contains(string(b), "ROTOR_SLOT=") {
		t.Errorf("setup got ROTOR_SLOT")
	}
	if _, err := os.Stat(filepath.Join(e.d.Config.Data, "state", slot.Dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state/slots exists (%v)", err)
	}
}

// SlotBusy is busy on exit 0, free on non-zero, and an error when the command can't finish.
func TestSlotBusy(t *testing.T) {
	cfg := config.Config{Root: t.TempDir(), Slots: config.Slots{Min: 1, Max: 3, Busy: `test "$ROTOR_SLOT" -eq 2`}}
	busy := dispatch.SlotBusy(cfg)
	if b, err := busy(t.Context(), 2); !b || err != nil {
		t.Errorf("slot 2 = %v, %v; want busy", b, err)
	}
	if b, err := busy(t.Context(), 1); b || err != nil {
		t.Errorf("slot 1 = %v, %v; want free", b, err)
	}
	if dispatch.SlotBusy(config.Config{}) != nil {
		t.Error("SlotBusy without busy isn't nil")
	}
	cfg.Root = filepath.Join(t.TempDir(), "missing")
	if _, err := dispatch.SlotBusy(cfg)(t.Context(), 1); err == nil {
		t.Error("a probe that can't start isn't an error")
	}
}
