package reconcile_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/slot"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// staleProject is newProject with a bare origin holding main and every kind of stale worktree
// under worktree_root (a symlink to a real directory when linked), next to an active job's own.
func staleProject(t *testing.T, linked bool) *project {
	t.Helper()
	p := newProject(t, 3)
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, p.root, "init", "-q", "--bare", origin)
	testutil.Git(t, p.root, "remote", "add", "origin", origin)
	testutil.Git(t, p.root, "push", "-q", "origin", "main")
	testutil.Git(t, p.root, "fetch", "-q", "origin")
	wt := filepath.Join(t.TempDir(), "wt")
	if linked {
		if err := os.Symlink(t.TempDir(), wt); err != nil {
			t.Fatal(err)
		}
	}
	p.cfg.WorktreeRoot = wt
	add := func(serial int) string {
		f, err := job.Find(p.root, serial)
		if err != nil {
			t.Fatal(err)
		}
		plan := dispatch.JobPlanFor(p.cfg, f)
		testutil.Git(t, p.root, "worktree", "add", "-q", "-b", plan.Branch, plan.Worktree)
		return plan.Worktree
	}
	// under adds worktree_root/name on a new branch, detached at HEAD when branch is "".
	under := func(name, branch string) string {
		path := filepath.Join(wt, name)
		if branch == "" {
			testutil.Git(t, p.root, "worktree", "add", "-q", "--detach", path, "HEAD")
		} else {
			testutil.Git(t, p.root, "worktree", "add", "-q", "-b", branch, path)
		}
		return path
	}

	writeJob(t, p.root, 1, ticket.Failed) // clean: safe
	add(1)
	writeJob(t, p.root, 2, ticket.Failed) // dirty: unsafe
	testutil.WriteFile(t, add(2), "wip.txt", "wip\n")
	writeJob(t, p.root, 3, ticket.InProgress) // active: its own worktree stays, a review one is stale
	add(3)
	under("proj-00003-review-security", "")
	writeJob(t, p.root, 4, ticket.Review) // in review: its review worktree is live
	add(4)
	under("proj-00004-review-security", "")
	writeJob(t, p.root, 5, ticket.InProgress) // active, its directory deleted: never touched
	if err := os.RemoveAll(add(5)); err != nil {
		t.Fatal(err)
	}
	under("00009", "rotor/00009-gone")                                             // orphan job worktree
	under("proj-00010-review-judge", "")                                           // orphan review worktree
	testutil.WriteFile(t, under("00011", "rotor/00011-dirty"), "wip.txt", "wip\n") // dirty orphan
	if err := os.RemoveAll(under("00012", "rotor/00012-missing")); err != nil {    // deleted by hand
		t.Fatal(err)
	}
	under("scratch", "") // not named like rotor's
	return p
}

// itemLine is it as a test reads it: kind, serial, safe or the reasons.
func itemLine(it reconcile.StaleItem) string {
	state := "safe"
	if r := it.Unsafe(); len(r) > 0 {
		state = strings.Join(r, "; ")
	}
	return string(it.Kind) + " " + job.FormatSerial(it.Serial) + " " + filepath.Base(it.Path) + " " + state
}

func TestStale(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "symlinked root"}[linked], func(t *testing.T) {
			p := staleProject(t, linked)
			store, err := job.Load(p.root)
			if err != nil {
				t.Fatal(err)
			}
			rep, err := reconcile.Stale(t.Context(), p.cfg, p.core, gitx.Git{}, store)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, it := range rep.Items {
				got = append(got, itemLine(it))
			}
			want := []string{
				"job 00001 . safe",
				"job 00002 . worktree has uncommitted changes",
				"review 00003 proj-00003-review-security safe",
				"orphan 00009 00009 safe",
				"orphan 00010 proj-00010-review-judge safe",
				"orphan 00011 00011 worktree has uncommitted changes",
				"missing 00012 00012 safe",
			}
			if !slices.Equal(got, want) {
				t.Errorf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if rep.NoTerminals {
				t.Error("NoTerminals with a core")
			}
			for _, it := range rep.Items {
				if it.Kind == reconcile.StaleJob && it.Leftovers.Worktree != dispatch.JobPlanFor(p.cfg, it.Job).Worktree {
					t.Errorf("%s: worktree %q, want as configured", it, it.Leftovers.Worktree)
				}
				if it.Kind != reconcile.StaleJob && filepath.Dir(it.Path) != p.cfg.WorktreeDir() {
					t.Errorf("%s: path %q, want under the configured root %s", it.Kind, it.Path, p.cfg.WorktreeDir())
				}
				if it.Kind == reconcile.StaleOrphan && it.Serial == 9 && it.Branch != "rotor/00009-gone" {
					t.Errorf("orphan branch = %q", it.Branch)
				}
			}
			if n, unsafe := rep.Count(reconcile.StaleOrphan); n != 3 || unsafe != 1 {
				t.Errorf("orphans %d (%d unsafe), want 3 (1)", n, unsafe)
			}
		})
	}
}

// A slot record whose worktree is gone is an orphaned slot, always safe; a slot of a worktree
// that exists, or of an active job's own worktree even with its directory gone, is not.
func TestStaleSlots(t *testing.T) {
	p := staleProject(t, false)
	data := p.cfg.Data
	f5, err := job.Find(data, 5)
	if err != nil {
		t.Fatal(err)
	}
	f1, err := job.Find(data, 1)
	if err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "00007")
	for _, rec := range []slot.Record{
		// A review worktree of job 00004, in review, not made yet: never stale.
		{Slot: 4, Worktree: filepath.Join(p.cfg.WorktreeDir(), "proj-00004-review-tests"), Job: "00004"},
		{Slot: 1, Worktree: dispatch.JobPlanFor(p.cfg, f1).Worktree, Job: "00001"},
		{Slot: 2, Worktree: gone, Job: "00007"},
		{Slot: 3, Worktree: dispatch.JobPlanFor(p.cfg, f5).Worktree, Job: "00005"},
	} {
		if err := slot.Claim(data, rec); err != nil {
			t.Fatal(err)
		}
	}
	store, err := job.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := reconcile.Stale(t.Context(), p.cfg, p.core, gitx.Git{}, store)
	if err != nil {
		t.Fatal(err)
	}
	var slots []reconcile.StaleItem
	for _, it := range rep.Items {
		if it.Kind == reconcile.StaleSlot {
			slots = append(slots, it)
		}
	}
	if len(slots) != 1 || slots[0].Slot != 2 || slots[0].Path != gone || slots[0].Serial != 7 || len(slots[0].Unsafe()) != 0 {
		t.Fatalf("slot items = %+v", slots)
	}
	if got := slots[0].String(); got != "slot 2: "+gone+" (gone)" {
		t.Errorf("String = %q", got)
	}
	if n, _ := rep.Count(reconcile.StaleSlot); n != 1 || reconcile.StaleSlot.Noun(n) != "orphaned slot" {
		t.Errorf("count %d, noun %q", n, reconcile.StaleSlot.Noun(n))
	}
	if rep.Items[len(rep.Items)-1].Kind != reconcile.StaleSlot {
		t.Errorf("slots aren't listed last: %v", rep.Items)
	}
}

// An orphan whose branch has commits not in the base is unsafe; without a core the report has no
// terminals and says so; a job whose only leftover is a live terminal is found, unsafe.
func TestStaleUnmergedAndTerminals(t *testing.T) {
	p := newProject(t, 3)
	p.cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	orphan := filepath.Join(p.cfg.WorktreeDir(), "00007")
	testutil.Git(t, p.root, "worktree", "add", "-q", "-b", "rotor/00007-x", orphan)
	testutil.Git(t, orphan, "commit", "-q", "--allow-empty", "-m", "work")
	writeJob(t, p.root, 1, ticket.Done)
	if _, err := p.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "proj", hc.LabelJob: "00001"}}); err != nil {
		t.Fatal(err)
	}
	store, err := job.Load(p.root)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := reconcile.Stale(t.Context(), p.cfg, p.core, gitx.Git{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 2 || !strings.HasPrefix(strings.Join(rep.Items[0].Unsafe(), ""), "terminal ") ||
		!slices.Equal(rep.Items[1].Unsafe(), []string{"branch has 1 commit"}) {
		t.Fatalf("items = %+v", rep.Items)
	}

	rep, err = reconcile.Stale(t.Context(), p.cfg, nil, gitx.Git{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.NoTerminals || len(rep.Items) != 1 || rep.Items[0].Kind != reconcile.StaleOrphan {
		t.Errorf("without a core: %+v", rep)
	}
}

// A job whose spec doesn't parse (job.Load leaves it out of Jobs) still exists: its clean
// worktree is never an orphan. An orphan with a live terminal labelled with its serial is unsafe.
func TestStaleUnreadJobAndLiveOrphan(t *testing.T) {
	p := newProject(t, 3)
	p.cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	testutil.WriteFile(t, p.root, "jobs/live-00002/spec.md", "---\nstatus: in-progress\nblocked_by: [\n---\n# Live\n")
	testutil.Git(t, p.root, "worktree", "add", "-q", "-b", "rotor/00002-live", filepath.Join(p.cfg.WorktreeDir(), "00002"))
	orphan := filepath.Join(p.cfg.WorktreeDir(), "00007")
	testutil.Git(t, p.root, "worktree", "add", "-q", "-b", "rotor/00007-x", orphan)
	term, err := p.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "proj", hc.LabelJob: "00007"}})
	if err != nil {
		t.Fatal(err)
	}
	store, err := job.Load(p.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.Problems) == 0 || store.Get(2) != nil {
		t.Fatalf("job 00002 parsed: problems %v", store.Problems)
	}

	rep, err := reconcile.Stale(t.Context(), p.cfg, p.core, gitx.Git{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].Serial != 7 ||
		!slices.Equal(rep.Items[0].Unsafe(), []string{"terminal " + term.Address + " is live"}) {
		t.Errorf("items = %+v, want only orphan 00007, unsafe for its live terminal", rep.Items)
	}
}

// A goal's measure worktree is stale while no measurer of its goal is live; a live one's isn't,
// and neither is the slot its record holds. Without a core it is listed unsafe.
func TestStaleMeasure(t *testing.T) {
	p := newProject(t, 3)
	p.cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	for _, slug := range []string{"port", "docs"} {
		testutil.Git(t, p.root, "worktree", "add", "-q", "--detach", dispatch.MeasureWorktree(p.cfg, slug), "HEAD")
	}
	if _, err := p.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleMeasurer, hc.LabelGoal: "docs",
	}}); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(p.cfg.WorktreeDir(), "proj-goal-web-measure")
	for _, rec := range []slot.Record{
		{Slot: 1, Worktree: gone, Goal: "web"},
		{Slot: 2, Worktree: filepath.Join(p.cfg.WorktreeDir(), "proj-goal-api-measure"), Goal: "docs"},
	} {
		if err := slot.Claim(p.cfg.Data, rec); err != nil {
			t.Fatal(err)
		}
	}
	store, err := job.Load(p.root)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := reconcile.Stale(t.Context(), p.cfg, p.core, gitx.Git{}, store)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range rep.Items {
		got = append(got, itemLine(it)+" "+it.Goal)
	}
	want := []string{"measure 00000 proj-goal-port-measure safe port", "slot 00000 proj-goal-web-measure safe web"}
	if !slices.Equal(got, want) {
		t.Fatalf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if s := rep.Items[0].String(); s != "goal port: "+dispatch.MeasureWorktree(p.cfg, "port") {
		t.Errorf("String = %q", s)
	}
	if n, _ := rep.Count(reconcile.StaleMeasure); reconcile.StaleMeasure.Noun(n) != "stale measure worktree" {
		t.Errorf("noun = %q", reconcile.StaleMeasure.Noun(n))
	}

	rep, err = reconcile.Stale(t.Context(), p.cfg, nil, gitx.Git{}, store)
	if err != nil {
		t.Fatal(err)
	}
	if n, unsafe := rep.Count(reconcile.StaleMeasure); n != 2 || unsafe != 2 {
		t.Errorf("without a core: %d measure worktrees (%d unsafe), want 2 (2)", n, unsafe)
	}
}
