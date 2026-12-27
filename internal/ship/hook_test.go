package ship_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/testutil"
)

// hookEnv is a repo with a bare origin and [ship] on, and the hook over a fake core, headless.
func hookEnv(t *testing.T) (*ship.Hook, *hctest.Fake, config.Config) {
	t.Helper()
	root := testutil.GitRepo(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, root, "init", "-q", "--bare", origin)
	testutil.Git(t, root, "remote", "add", "origin", origin)
	testutil.Git(t, root, "push", "-q", "origin", "main")
	testutil.Git(t, root, "fetch", "-q", "origin")
	cfg := config.Default(root)
	cfg.Data, cfg.Project = t.TempDir(), "proj"
	cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	cfg.Ship = config.Ship{Build: []string{"make"}, Deliver: []string{"cp"}, Timeout: time.Minute, Keep: 5}
	cfg = cfg.ProjectOf().Primary().Config
	core := hctest.New()
	return &ship.Hook{D: &dispatch.Dispatcher{Config: cfg, Core: core, Git: gitx.Git{}}, Rotor: "/bin/rotor"}, core, cfg
}

func TestHookObserve(t *testing.T) {
	h, _, cfg := hookEnv(t)
	head := testutil.Git(t, cfg.Root, "rev-parse", "origin/main")
	f := h.Observe(t.Context(), cfg)
	if f.Err != "" || f.Head != head || f.Repo != cfg.Repo {
		t.Fatalf("facts = %+v, want head %s", f, head)
	}
	// A merge pushed from elsewhere is seen once the fetch is due.
	testutil.WriteFile(t, cfg.Root, "app/main.go", "package main\n")
	testutil.Git(t, cfg.Root, "add", ".")
	testutil.Git(t, cfg.Root, "commit", "-q", "-m", "app")
	testutil.Git(t, cfg.Root, "push", "-q", "origin", "HEAD:main")
	testutil.Git(t, cfg.Root, "update-ref", "refs/remotes/origin/main", head) // as if not fetched yet
	if f := h.Observe(t.Context(), cfg); f.Head != head {
		t.Fatalf("head before the next fetch = %s, want %s", f.Head, head)
	}
	clock := time.Now().Add(time.Hour)
	h.Now = func() time.Time { return clock }
	moved := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
	if _, err := ship.Update(cfg.Data, cfg.Repo, func(r *ship.Record) error { r.Shipped = head; return nil }); err != nil {
		t.Fatal(err)
	}
	cfg.Ship.When = []string{"app/**"}
	f = h.Observe(t.Context(), cfg)
	if f.Head != moved || !slices.Equal(f.Changed, []string{"app/main.go"}) {
		t.Fatalf("facts after the fetch = %+v, want head %s with app/main.go changed", f, moved)
	}
}

// Start claims the build in the record and runs rotor ship run in a labelled shipper terminal;
// a second start is refused while it is live.
func TestHookStart(t *testing.T) {
	h, core, cfg := hookEnv(t)
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
	if _, err := ship.Update(cfg.Data, cfg.Repo, func(r *ship.Record) error { r.Request = &ship.Request{}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context(), cfg.Repo, head, false); err != nil {
		t.Fatal(err)
	}
	rec, _ := ship.Load(cfg.Data, cfg.Repo)
	// The request stays until the build runs, so a start lost before then is tried again.
	if !rec.Building() || rec.Attempt.SHA != head || rec.Attempt.Terminal == "" || rec.Attempt.Ran || rec.Request == nil {
		t.Fatalf("record = %+v", rec)
	}
	term, err := core.Get(t.Context(), rec.Attempt.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if term.Label(hc.LabelRole) != hc.RoleShipper || term.Label(hc.LabelRepo) != cfg.Repo || term.Job() != "" || !term.Ships(cfg.Repo) {
		t.Errorf("labels = %v", term.Labels)
	}
	if got := strings.Join(term.Argv, " "); got != "/bin/rotor ship run --repo "+cfg.Repo+" --sha "+head || term.Cwd != cfg.Root {
		t.Errorf("runs %q in %s", got, term.Cwd)
	}
	if err := h.Start(t.Context(), cfg.Repo, head, false); !errors.Is(err, ship.ErrBusy) {
		t.Errorf("second start = %v, want ErrBusy", err)
	}
	// The delivery of a build rotor doesn't keep is refused, and changes nothing.
	if err := core.Finish(rec.Attempt.Terminal, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ship.Update(cfg.Data, cfg.Repo, func(r *ship.Record) error { r.Attempt.Outcome = ship.Failed; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context(), cfg.Repo, head, true); !errors.Is(err, ship.ErrNotKept) {
		t.Errorf("deliver an unkept build = %v, want ErrNotKept", err)
	}
	if _, err := core.Get(t.Context(), rec.Attempt.Terminal); err == nil {
		t.Error("the finished shipper wasn't closed")
	}
}

// A start whose terminal fails puts the record back.
func TestHookStartFailureUnclaims(t *testing.T) {
	h, core, cfg := hookEnv(t)
	core.Fail("terminal.run", errors.New("core down"))
	if err := h.Start(t.Context(), cfg.Repo, "abc", false); err == nil {
		t.Fatal("want the start to fail")
	}
	if rec, _ := ship.Load(cfg.Data, cfg.Repo); rec.Attempt != nil {
		t.Fatalf("record = %+v, want no attempt", rec)
	}
}

func TestMarkLost(t *testing.T) {
	data := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := ship.Update(data, "app", func(r *ship.Record) error {
		r.Attempt = &ship.Attempt{SHA: "a", Outcome: ship.Building, Started: now, Ran: true}
		r.Delivery = &ship.Delivery{SHA: "b", Started: now}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := ship.MarkLost(data, "app", now); err != nil {
		t.Fatal(err)
	}
	rec, _ := ship.Load(data, "app")
	if rec.Attempt.Outcome != ship.Failed || rec.Delivering() || rec.Delivery.Attempts != 1 || !rec.Delivery.Next.Equal(now.Add(time.Minute)) {
		t.Fatalf("record = %+v / %+v", rec.Attempt, rec.Delivery)
	}
}

// A build whose claim was written but which never ran isn't a failure: the claim is cleared, so the
// next pass tries it again, and mgmt hears nothing.
func TestMarkLostBeforeItRan(t *testing.T) {
	data := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := ship.Update(data, "app", func(r *ship.Record) error {
		r.Shipped = "old"
		r.Attempt = &ship.Attempt{SHA: "new", Outcome: ship.Building, Started: now}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := ship.MarkLost(data, "app", now); err != nil {
		t.Fatal(err)
	}
	rec, _ := ship.Load(data, "app")
	if rec.Attempt != nil {
		t.Fatalf("attempt = %+v, want the claim cleared", rec.Attempt)
	}
	if d := ship.Next(rec, "new", nil, nil); d.Step != ship.Build || d.SHA != "new" {
		t.Errorf("Next = %+v, want the build tried again", d)
	}
}

// A ship terminal that keeps going before its build starts fails the build after MaxLostStarts
// lost claims in a row, so it stops being started and mgmt hears of it.
func TestMarkLostRepeatedly(t *testing.T) {
	data := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 1; i <= ship.MaxLostStarts; i++ {
		if _, err := ship.Update(data, "app", func(r *ship.Record) error {
			r.Request = &ship.Request{SHA: "new"}
			r.Attempt = &ship.Attempt{SHA: "new", Outcome: ship.Building, Started: now}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := ship.MarkLost(data, "app", now); err != nil {
			t.Fatal(err)
		}
		rec, _ := ship.Load(data, "app")
		if i < ship.MaxLostStarts {
			if rec.Attempt != nil || rec.LostStarts != i {
				t.Fatalf("loss %d: %+v", i, rec)
			}
			continue
		}
		if rec.Attempt == nil || rec.Attempt.Outcome != ship.Failed || rec.Request != nil || rec.LostStarts != 0 {
			t.Fatalf("loss %d: %+v", i, rec)
		}
		if d := ship.Next(rec, "new", nil, nil); d.Step != ship.Nothing {
			t.Errorf("Next after the failure = %+v", d)
		}
	}
}
