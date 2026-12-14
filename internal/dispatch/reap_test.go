package dispatch_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// transcript is a one-request Opus transcript with in input and out output tokens.
func transcript(in, out int) string {
	return `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","message":{"id":"m","model":"claude-opus-5-5","usage":{"input_tokens":` +
		strconv.Itoa(in) + `,"output_tokens":` + strconv.Itoa(out) + `}}}` + "\n"
}

func loadDigest(root string) (cost.Digest, error) {
	var d cost.Digest
	data, err := os.ReadFile(cost.DigestPath(root, 1))
	if err == nil {
		err = json.Unmarshal(data, &d)
	}
	return d, err
}

// Reap writes the job's cost digest from the sessions its event log records, before removing
// anything, and rewrites it only when it changed.
func TestReapWritesCostDigest(t *testing.T) {
	e := newEnv(t)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	testutil.WriteFile(t, claude, "projects/-wt-00001/aaaa-1.jsonl", transcript(1_000_000, 0))
	testutil.WriteFile(t, claude, "projects/-wt-00001/bbbb-2.jsonl", transcript(0, 1_000_000))
	testutil.WriteFile(t, claude, "projects/-wt-00001/cccc-3.jsonl", transcript(500_000, 0))
	for _, ev := range []events.Event{
		{Ticket: "00001", From: "ready", To: "in-progress", Actor: "rotor", Detail: "worker t1, session aaaa-1"},
		{Ticket: "00001", From: "in-progress", To: "grading", Actor: "worker"},
		{Ticket: "00001", Actor: "rotor", Detail: "grade: grader t2 for 00001/02, session bbbb-2; grader t3 for 00001/04, session cccc-3"},
		{Ticket: "00001", Actor: "rotor", Detail: "grade: 00001/04: no verdict; retrying with grader t4, session dddd-4"},
	} {
		e.must(events.Append(e.root, ev))
	}
	if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}

	res, err := e.d.Reap(t.Context(), 1, false)
	if err != nil || res.Digest != "" {
		t.Fatalf("reap = %+v, %v", res, err)
	}
	d, err := loadDigest(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if d.Serial != 1 || d.Slug != "rotor" || d.Kind != "feature" || d.Tickets != 3 {
		t.Errorf("digest job = %d %q %q %d", d.Serial, d.Slug, d.Kind, d.Tickets)
	}
	type row struct {
		id, role, subject string
		round             int
		missing           bool
	}
	var got []row
	for _, s := range d.Sessions {
		got = append(got, row{s.ID, s.Role, s.Subject, s.Round, s.Missing})
	}
	want := []row{
		{"aaaa-1", "worker", "", 1, false},
		{"bbbb-2", "grader", "00001/02", 1, false},
		{"cccc-3", "grader", "00001/04", 1, false},
		{"dddd-4", "grader", "00001/04", 1, true},
	}
	if len(got) != len(want) {
		t.Fatalf("sessions = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("session %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// Opus: $4 input, $20 output per Mtok.
	if w := d.Totals.Roles["worker"]; w.Dollars.Total != 4 || w.Tokens.Input != 1_000_000 {
		t.Errorf("worker = %+v", w)
	}
	if g := d.Totals.Roles["grader"]; g.Sessions != 2 || g.Dollars.Total != 22 || g.Tokens.Output != 1_000_000 {
		t.Errorf("grader = %+v", g)
	}
	if a := d.Totals.All; a.Dollars.Total != 26 || a.Dollars.Input != 6 || a.Dollars.Output != 20 || d.Missing != 1 {
		t.Errorf("all = %+v, missing %d", a, d.Missing)
	}

	path := cost.DigestPath(e.root, 1)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	e.must(os.Chtimes(path, old, old))
	if _, err := e.d.Reap(t.Context(), 1, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("second reap rewrote an unchanged digest (%v)", err)
	}
}

// A digest that can't be written doesn't stop the reap: it is noted in the result.
func TestReapDigestFailureDoesNotStopReap(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	e.must(events.Append(e.root, events.Event{Ticket: "00001", Detail: "worker t1, session aaaa-1"}))
	testutil.WriteFile(t, e.root, cost.Dir, "not a directory")

	got, err := e.d.Reap(t.Context(), 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Digest, "cost digest failed: ") || got.Worktree != res.Worktree {
		t.Errorf("reap = %+v", got)
	}
	e.assertClean(t)
}

// No session in the log, no digest.
func TestReapWithoutSessionsWritesNoDigest(t *testing.T) {
	e := newEnv(t)
	if _, err := e.d.Reap(t.Context(), 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.root, cost.Dir)); !os.IsNotExist(err) {
		t.Errorf("costs dir: %v", err)
	}
}

// reapable dispatches job 00001 and fails it, so it can be reaped without force.
func reapable(t *testing.T, e *env) dispatch.Result {
	t.Helper()
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	return res
}

// Reap runs teardown in the worktree, while it still exists, then removes the worktree and branch.
func TestReapRunsTeardown(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Teardown = []string{`test -e "$ROTOR_WORKTREE/.git" && test "$ROTOR_BRANCH" = "$(git branch --show-current)" && touch "$ROTOR_ROOT/torn-$ROTOR_JOB"`}
	res := reapable(t, e)
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil || got.Teardown != "" {
		t.Fatalf("reap = %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "torn-00001")); err != nil {
		t.Errorf("teardown didn't run in the worktree: %v", err)
	}
	if got.Worktree != res.Worktree || got.Branch != res.Branch {
		t.Errorf("reap = %+v, want worktree and branch removed", got)
	}
	e.assertClean(t)
}

// A failing teardown is noted and doesn't stop the reap.
func TestReapTeardownFails(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Teardown = []string{"echo stuck >&2; false"}
	reapable(t, e)
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := `teardown failed: "echo stuck >&2; false": exit status 1`; got.Teardown != want {
		t.Errorf("Teardown = %q, want %q", got.Teardown, want)
	}
	if got.Worktree == "" || got.Branch == "" {
		t.Errorf("reap = %+v, want worktree and branch removed", got)
	}
	e.assertClean(t)
}

// Reap runs no teardown when there is no worktree to tear down, or when it removes nothing.
func TestReapSkipsTeardown(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, *env, dispatch.Result)
		force   bool
		wantErr bool
	}{
		{"worktree already gone", func(t *testing.T, e *env, res dispatch.Result) {
			testutil.Git(t, e.root, "worktree", "remove", "--force", res.Worktree)
		}, false, false},
		{"active job refused", func(t *testing.T, e *env, _ dispatch.Result) {
			if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.Ready, Actor: ticket.Human}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := job.Transition(e.root, job.Request{Serial: 1, To: ticket.InProgress, Actor: ticket.Rotor}); err != nil {
				t.Fatal(err)
			}
		}, false, true},
		{"closing a terminal fails", func(_ *testing.T, e *env, _ dispatch.Result) {
			e.core.Fail("terminal.kill", errors.New("boom"))
		}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			marker := filepath.Join(t.TempDir(), "torn")
			e.d.Config.Teardown = []string{"touch " + marker}
			res := reapable(t, e)
			tc.prepare(t, e, res)
			_, err := e.d.Reap(t.Context(), 1, tc.force)
			if (err != nil) != tc.wantErr {
				t.Fatalf("reap err = %v, want error %v", err, tc.wantErr)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("teardown ran (%v)", err)
			}
		})
	}
}

// A job's live shaping session is a person's: reap leaves it running.
func TestReapLeavesShaper(t *testing.T) {
	e := newEnv(t)
	shaper, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelJob: "00001",
	}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.Terminals, shaper.Address) {
		t.Errorf("reap closed the shaping session: %+v", res)
	}
	if term, err := e.core.Get(t.Context(), shaper.Address); err != nil || !term.Live() {
		t.Errorf("shaping session after reap: %+v, %v", term, err)
	}
}
