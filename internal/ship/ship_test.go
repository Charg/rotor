package ship_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/ship"
)

func TestNext(t *testing.T) {
	failed := &ship.Attempt{SHA: "h", Outcome: ship.Failed}
	for _, tc := range []struct {
		name    string
		rec     ship.Record
		head    string
		changed []string
		when    []string
		want    ship.Decision
	}{
		{name: "no record builds head", head: "h", want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "first ship"}},
		{name: "no head", rec: ship.Record{Shipped: "a"}},
		{name: "head shipped", rec: ship.Record{Shipped: "h"}, head: "h"},
		{name: "moved", rec: ship.Record{Shipped: "a"}, head: "h", want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "the default branch moved"}},
		{name: "failed at head", rec: ship.Record{Shipped: "a", Attempt: failed}, head: "h"},
		{name: "failed at head, first ship", rec: ship.Record{Attempt: failed}, head: "h"},
		{name: "failed earlier", rec: ship.Record{Shipped: "a", Attempt: &ship.Attempt{SHA: "b", Outcome: ship.Failed}}, head: "h",
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "the default branch moved"}},
		{name: "building", rec: ship.Record{Shipped: "a", Attempt: &ship.Attempt{SHA: "b", Outcome: ship.Building}}, head: "h"},
		{name: "request retries a failed head", rec: ship.Record{Shipped: "a", Attempt: failed, Request: &ship.Request{}}, head: "h",
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "requested"}},
		{name: "request of a sha", rec: ship.Record{Shipped: "h", Request: &ship.Request{SHA: "x"}}, head: "h",
			want: ship.Decision{Step: ship.Build, SHA: "x", Reason: "requested"}},
		{name: "request waits for a build", rec: ship.Record{Attempt: &ship.Attempt{SHA: "b", Outcome: ship.Building}, Request: &ship.Request{}}, head: "h"},
		{name: "when: nothing matches", rec: ship.Record{Shipped: "a"}, head: "h", changed: []string{"docs/x.md"}, when: []string{"app/**"},
			want: ship.Decision{Step: ship.Skip, SHA: "h", Reason: "no change matches when"}},
		{name: "when: a match", rec: ship.Record{Shipped: "a"}, head: "h", changed: []string{"docs/x.md", "app/main.go"}, when: []string{"app/**"},
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "the default branch moved"}},
		{name: "when: changes unknown", rec: ship.Record{Shipped: "a"}, head: "h", when: []string{"app/**"},
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "the default branch moved"}},
		{name: "when: first ship builds", head: "h", changed: []string{}, when: []string{"app/**"},
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "first ship"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ship.Next(tc.rec, tc.head, tc.changed, tc.when); got != tc.want {
				t.Fatalf("Next = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDeliveryDue(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		d    *ship.Delivery
		want bool
	}{
		{nil, false},
		{&ship.Delivery{SHA: "a"}, true},
		{&ship.Delivery{SHA: "a", Next: now}, true},
		{&ship.Delivery{SHA: "a", Next: now.Add(time.Second)}, false},
		{&ship.Delivery{SHA: "a", Started: now}, false},
	} {
		if got := ship.DeliveryDue(ship.Record{Delivery: tc.d}, now); got != tc.want {
			t.Errorf("DeliveryDue(%+v) = %v, want %v", tc.d, got, tc.want)
		}
	}
}

// fakeGit is a strict git: CheckoutDetached needs a worktree AddDetached made, AddDetached a
// path that isn't one yet.
type fakeGit struct {
	mu    sync.Mutex
	trees map[string]string // worktree path → head
	calls []string
}

func (g *fakeGit) Worktrees(_ context.Context, dir string) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []string{dir}
	for p := range g.trees {
		out = append(out, p)
	}
	slices.Sort(out[1:])
	return out, nil
}

func (g *fakeGit) AddDetached(_ context.Context, _, path, sha string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, "add "+sha)
	if _, ok := g.trees[path]; ok {
		return fmt.Errorf("%s is already a worktree", path)
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	if g.trees == nil {
		g.trees = map[string]string{}
	}
	g.trees[path] = sha
	return nil
}

func (g *fakeGit) CheckoutDetached(_ context.Context, path, sha string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, "checkout "+sha)
	if _, ok := g.trees[path]; !ok {
		return fmt.Errorf("%s is not a worktree", path)
	}
	g.trees[path] = sha
	return nil
}

func (g *fakeGit) PruneWorktrees(context.Context, string) error { return nil }

// runs records the commands a fake Runner ran.
type run struct {
	dir, command string
	env          map[string]string
}

type fakeRunner struct {
	mu   sync.Mutex
	runs []run
	// do is what each command does (nil: succeed, writing an artifact on a build).
	do func(r run) error
}

func (f *fakeRunner) Run(_ context.Context, dir string, env map[string]string, command string, _ time.Duration, _ io.Writer) error {
	r := run{dir: dir, command: command, env: maps.Clone(env)}
	f.mu.Lock()
	f.runs = append(f.runs, r)
	do := f.do
	f.mu.Unlock()
	if do != nil {
		return do(r)
	}
	if command == "build" {
		return os.WriteFile(filepath.Join(env[ship.EnvArtifacts], "app.apk"), []byte(env[ship.EnvSHA]), 0o644)
	}
	return nil
}

type env struct {
	s     ship.Shipper
	git   *fakeGit
	run   *fakeRunner
	now   time.Time
	clock *time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Data, cfg.Repo = t.TempDir(), "app"
	cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	cfg.Ship = config.Ship{Build: []string{"build"}, Deliver: []string{"deliver"}, Timeout: time.Minute, Keep: 5}
	e := &env{git: &fakeGit{}, run: &fakeRunner{}, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	e.clock = &e.now
	e.s = ship.Shipper{Config: cfg, Git: e.git, Run: e.run.Run, Now: func() time.Time { return *e.clock }, LaneWait: 50 * time.Millisecond}
	return e
}

func (e *env) record(t *testing.T) ship.Record {
	t.Helper()
	r, err := ship.Load(e.s.Config.Data, "app")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBuild(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	a, err := e.s.Build(ctx, "sha1")
	if err != nil || a.Outcome != ship.Built {
		t.Fatalf("Build = %+v, %v", a, err)
	}
	rec := e.record(t)
	if rec.Shipped != "sha1" || rec.Attempt == nil || rec.Attempt.Outcome != ship.Built || rec.Delivery == nil || rec.Delivery.SHA != "sha1" {
		t.Fatalf("record = %+v", rec)
	}
	// MarkLost tells a build that ran from a claim that didn't by Ran.
	if !rec.Attempt.Ran || rec.Attempt.Pinned || rec.Delivery.Requested {
		t.Fatalf("attempt = %+v, delivery = %+v", rec.Attempt, rec.Delivery)
	}
	wt := e.s.Config.ShipWorktree()
	r := e.run.runs[0]
	if r.dir != wt || r.command != "build" {
		t.Fatalf("ran %q in %s, want build in the ship worktree %s", r.command, r.dir, wt)
	}
	want := map[string]string{
		"ROTOR_ROOT": e.s.Config.Root, "ROTOR_REPO": "app", "ROTOR_PROJECT": e.s.Config.Project,
		"ROTOR_SHIP_SHA": "sha1", "ROTOR_SHIP_PREV": "", "ROTOR_ARTIFACTS": filepath.Join(e.s.Config.Data, "state", "artifacts", "app", "ship", ".building-sha1"),
	}
	if !maps.Equal(r.env, want) {
		t.Fatalf("env = %v, want %v", r.env, want)
	}

	if _, err := e.s.Build(ctx, "sha2"); err != nil {
		t.Fatal(err)
	}
	if got := e.git.calls; !slices.Equal(got, []string{"add sha1", "checkout sha2"}) {
		t.Fatalf("git calls = %q, want the worktree made once and then moved", got)
	}
	if got := e.run.runs[1].env["ROTOR_SHIP_PREV"]; got != "sha1" {
		t.Fatalf("second build's ROTOR_SHIP_PREV = %q, want sha1", got)
	}
	rec = e.record(t)
	if rec.Shipped != "sha2" || rec.Delivery.SHA != "sha2" || len(rec.Builds) != 2 || rec.Builds[0].SHA != "sha2" || rec.Builds[0].Prev != "sha1" {
		t.Fatalf("record = %+v", rec)
	}
}

// The ship worktree's place taken by something that isn't one fails the build, never removes it.
func TestBuildWorktreeInTheWay(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.s.Config.ShipWorktree(), 0o755); err != nil {
		t.Fatal(err)
	}
	a, err := e.s.Build(t.Context(), "sha1")
	if err != nil || a.Outcome != ship.Failed || !strings.Contains(a.Tail, "is not a worktree") {
		t.Fatalf("Build = %+v, %v", a, err)
	}
	if len(e.run.runs) != 0 {
		t.Fatalf("ran %v", e.run.runs)
	}
}

func TestBuildEmptyArtifactsFails(t *testing.T) {
	e := newEnv(t)
	e.run.do = func(run) error { return nil }
	a, err := e.s.Build(t.Context(), "sha1")
	if err != nil || a.Outcome != ship.Failed || !strings.Contains(a.Tail, "empty") {
		t.Fatalf("Build = %+v, %v", a, err)
	}
	rec := e.record(t)
	if rec.Shipped != "" || rec.Delivery != nil || len(rec.Builds) != 0 || rec.Attempt.Outcome != ship.Failed || rec.Attempt.Ended.IsZero() {
		t.Fatalf("record = %+v", rec)
	}
	if _, err := os.Stat(ship.ArtifactsDir(e.s.Config, "sha1")); !os.IsNotExist(err) {
		t.Errorf("a failed build's artifacts directory stays: %v", err)
	}
}

func TestBuildFailureKeepsTail(t *testing.T) {
	e := newEnv(t)
	e.run.do = func(run) error {
		return &hook.Error{Command: "build", Err: errors.New("exit status 2"), Tail: "gradle: compile error"}
	}
	a, err := e.s.Build(t.Context(), "sha1")
	if err != nil || a.Outcome != ship.Failed || !strings.Contains(a.Tail, "exit status 2") || !strings.Contains(a.Tail, "gradle: compile error") {
		t.Fatalf("Build = %+v, %v", a, err)
	}
}

func TestBuildKeeps(t *testing.T) {
	e := newEnv(t)
	e.s.Config.Ship.Keep = 2
	// A directory a killed build left goes too.
	stray := ship.ArtifactsDir(e.s.Config, "stray")
	if err := os.MkdirAll(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sha := range []string{"sha1", "sha2", "sha3"} {
		if a, err := e.s.Build(t.Context(), sha); err != nil || a.Outcome != ship.Built {
			t.Fatalf("Build(%s) = %+v, %v", sha, a, err)
		}
	}
	entries, err := os.ReadDir(e.s.Config.ShipArtifacts())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, en := range entries {
		names = append(names, en.Name())
	}
	if !slices.Equal(names, []string{"sha2", "sha3"}) {
		t.Fatalf("artifacts = %q, want the newest 2", names)
	}
	rec := e.record(t)
	if len(rec.Builds) != 2 || rec.Builds[0].SHA != "sha3" || rec.Builds[1].SHA != "sha2" {
		t.Fatalf("builds = %+v", rec.Builds)
	}
}

func TestBuildLaneBusy(t *testing.T) {
	e := newEnv(t)
	release, ok, err := ship.TryLane(e.s.Config.Data)
	if err != nil || !ok {
		t.Fatalf("TryLane = %v, %v", ok, err)
	}
	if busy, err := ship.LaneBusy(e.s.Config.Data); err != nil || !busy {
		t.Fatalf("LaneBusy = %v, %v; want busy", busy, err)
	}
	if _, err := e.s.Build(t.Context(), "sha1"); !errors.Is(err, ship.ErrBusy) {
		t.Fatalf("Build while busy = %v, want ErrBusy", err)
	}
	if _, err := e.s.Deliver(t.Context(), "sha1"); !errors.Is(err, ship.ErrBusy) {
		t.Fatalf("Deliver while busy = %v, want ErrBusy", err)
	}
	if len(e.run.runs) != 0 {
		t.Fatalf("ran %v while the lane was busy", e.run.runs)
	}
	if rec := e.record(t); rec.Attempt != nil {
		t.Fatalf("record = %+v, want untouched", rec)
	}
	release()
	if busy, err := ship.LaneBusy(e.s.Config.Data); err != nil || busy {
		t.Fatalf("LaneBusy after release = %v, %v", busy, err)
	}
	if a, err := e.s.Build(t.Context(), "sha1"); err != nil || a.Outcome != ship.Built {
		t.Fatalf("Build = %+v, %v", a, err)
	}
}

func TestDeliverBackoff(t *testing.T) {
	e := newEnv(t)
	if _, err := e.s.Build(t.Context(), "sha1"); err != nil {
		t.Fatal(err)
	}
	e.run.do = func(r run) error {
		if r.command == "deliver" {
			return &hook.Error{Command: "deliver", Err: errors.New("exit status 1"), Tail: "phone offline"}
		}
		return nil
	}
	first := e.now
	for i, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		d, err := e.s.Deliver(t.Context(), "")
		if err == nil || d == nil {
			t.Fatalf("try %d: Deliver = %+v, %v; want a failure", i+1, d, err)
		}
		if d.Attempts != i+1 || !d.Next.Equal(e.now.Add(want)) || !d.FirstFailure.Equal(first) || !strings.Contains(d.Error, "phone offline") || !d.Started.IsZero() {
			t.Fatalf("try %d: delivery = %+v, want next in %s", i+1, d, want)
		}
		if ship.DeliveryDue(e.record(t), e.now) {
			t.Fatalf("try %d: due again at once", i+1)
		}
		e.now = d.Next
	}
	last := e.run.runs[len(e.run.runs)-1]
	if last.env["ROTOR_SHIP_SHA"] != "sha1" || last.env["ROTOR_ARTIFACTS"] != ship.ArtifactsDir(e.s.Config, "sha1") {
		t.Fatalf("deliver env = %v", last.env)
	}
	e.run.do = nil
	if d, err := e.s.Deliver(t.Context(), ""); err != nil || d != nil {
		t.Fatalf("Deliver = %+v, %v", d, err)
	}
	rec := e.record(t)
	if rec.Delivery != nil || rec.Delivered != "sha1" {
		t.Fatalf("record = %+v", rec)
	}
}

func TestNewerBuildReplacesDelivery(t *testing.T) {
	e := newEnv(t)
	e.run.do = func(r run) error {
		if r.command == "deliver" {
			return errors.New("offline")
		}
		return os.WriteFile(filepath.Join(r.env[ship.EnvArtifacts], "a"), nil, 0o644)
	}
	if _, err := e.s.Build(t.Context(), "sha1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Deliver(t.Context(), ""); err == nil {
		t.Fatal("want a failed delivery")
	}
	if _, err := e.s.Build(t.Context(), "sha2"); err != nil {
		t.Fatal(err)
	}
	rec := e.record(t)
	if rec.Delivery == nil || rec.Delivery.SHA != "sha2" || rec.Delivery.Attempts != 0 || !ship.DeliveryDue(rec, e.now) {
		t.Fatalf("delivery = %+v, want sha2's, due now", rec.Delivery)
	}
}

func TestDeliverNotKept(t *testing.T) {
	e := newEnv(t)
	if _, err := e.s.Build(t.Context(), "sha1"); err != nil {
		t.Fatal(err)
	}
	_, err := e.s.Deliver(t.Context(), "gone")
	if !errors.Is(err, ship.ErrNotKept) || !strings.Contains(err.Error(), "kept: sha1") {
		t.Fatalf("Deliver(gone) = %v", err)
	}
}

// Update writes the record only when its content changes.
func TestUpdateWritesOnChange(t *testing.T) {
	data := t.TempDir()
	if _, err := ship.Update(data, "app", func(r *ship.Record) error { r.Shipped = "a"; return nil }); err != nil {
		t.Fatal(err)
	}
	path := ship.Path(data, "app")
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := ship.Update(data, "app", func(r *ship.Record) error { r.Shipped = "a"; return nil }); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.ModTime().Equal(old) {
		t.Fatalf("an unchanged record was rewritten: %v, %v", fi.ModTime(), err)
	}
	if _, err := ship.Update(data, "app", func(r *ship.Record) error { r.Shipped = "b"; return nil }); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.ModTime().Equal(old) {
		t.Fatalf("a changed record wasn't written: %v", err)
	}
}

func TestBackoff(t *testing.T) {
	for n, want := range map[int]time.Duration{0: time.Minute, 1: time.Minute, 2: 2 * time.Minute, 4: 8 * time.Minute, 5: 15 * time.Minute, 40: 15 * time.Minute} {
		if got := ship.Backoff(n); got != want {
			t.Errorf("Backoff(%d) = %s, want %s", n, got, want)
		}
	}
}

// A failed rebuild of a kept commit leaves its good build's artifacts and its delivery as they were.
func TestFailedRebuildKeepsTheBuild(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.s.Build(ctx, "sha1"); err != nil {
		t.Fatal(err)
	}
	e.run.do = func(r run) error {
		// It writes half a build before failing.
		_ = os.WriteFile(filepath.Join(r.env[ship.EnvArtifacts], "half.apk"), nil, 0o644)
		return errors.New("compile error")
	}
	a, err := e.s.Build(ctx, "sha1")
	if err != nil || a.Outcome != ship.Failed {
		t.Fatalf("rebuild = %+v, %v", a, err)
	}
	dir := ship.ArtifactsDir(e.s.Config, "sha1")
	if b, err := os.ReadFile(filepath.Join(dir, "app.apk")); err != nil || string(b) != "sha1" {
		t.Fatalf("kept artifacts after a failed rebuild: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "half.apk")); err == nil {
		t.Error("the failed rebuild's output leaked into the kept build")
	}
	if _, err := os.Stat(ship.StagingDir(e.s.Config, "sha1")); err == nil {
		t.Error("the staging directory is left behind")
	}
	rec := e.record(t)
	if _, ok := rec.Build("sha1"); !ok || rec.Delivery == nil || rec.Delivery.SHA != "sha1" {
		t.Fatalf("record = %+v", rec)
	}
	e.run.do = nil
	if _, err := e.s.Deliver(ctx, "sha1"); err != nil {
		t.Fatalf("deliver the kept build: %v", err)
	}
}

// A requested build of an older commit is kept and queued for delivery, but the head stays shipped,
// so the next pass doesn't rebuild the head over it.
func TestOlderBuildKeepsShipped(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for _, sha := range []string{"sha1", "sha2"} {
		if _, err := e.s.Build(ctx, sha); err != nil {
			t.Fatal(err)
		}
	}
	if err := ship.RequestBuild(e.s.Config.Data, "app", "sha1", e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Build(ctx, "sha1"); err != nil {
		t.Fatal(err)
	}
	rec := e.record(t)
	if rec.Shipped != "sha2" || rec.Delivery == nil || rec.Delivery.SHA != "sha1" || !rec.Delivery.Requested || !rec.Attempt.Pinned || rec.Request != nil {
		t.Fatalf("record = %+v / %+v", rec, rec.Delivery)
	}
	if d := ship.Next(rec, "sha2", nil, nil); d.Step != ship.Nothing {
		t.Errorf("Next at the shipped head = %+v, want nothing", d)
	}
	// A newer commit moves it on.
	if _, err := e.s.Build(ctx, "sha3"); err != nil {
		t.Fatal(err)
	}
	if rec := e.record(t); rec.Shipped != "sha3" {
		t.Errorf("shipped = %s, want sha3", rec.Shipped)
	}
}

// A rewritten default branch (a force-push: the new head doesn't descend from the shipped commit)
// is shipped by its build, and not built again.
func TestRewrittenBranchShipsOnce(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.s.Build(ctx, "sha2"); err != nil {
		t.Fatal(err)
	}
	builds := 0
	for range 3 {
		rec := e.record(t)
		d := ship.Next(rec, "sha1b", nil, nil)
		if d.Step != ship.Build {
			continue
		}
		builds++
		if _, err := e.s.Build(ctx, d.SHA); err != nil {
			t.Fatal(err)
		}
	}
	if rec := e.record(t); builds != 1 || rec.Shipped != "sha1b" {
		t.Fatalf("built the rewritten head %d times, shipped %s", builds, rec.Shipped)
	}
}

// A pinned build of the head itself leaves Shipped behind, and still isn't built again.
func TestNextBuiltAtHead(t *testing.T) {
	rec := ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Built, Pinned: true}}
	if d := ship.Next(rec, "new", nil, nil); d.Step != ship.Nothing {
		t.Errorf("Next = %+v", d)
	}
}
